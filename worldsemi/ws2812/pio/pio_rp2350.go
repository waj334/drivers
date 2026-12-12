//go:build rp2350

// Package pio is a pkg.si-go.dev/drivers/worldsemi/ws2812 Transport that
// generates the strip waveform on an RP2350 PIO state machine.
//
// The state machine pulls one byte per TX FIFO entry and shifts it out most
// significant bit first, so the transport is the same for RGB and RGBW
// strips. With DMA the CPU is free during a frame; without it the CPU feeds
// the 8-entry FIFO, which holds 80 µs of data, and a longer interruption
// latches the strip mid-frame.
package pio

import (
	"runtime"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/platform/raspberrypi/rp2350/hal/dma"
	"pkg.si-go.dev/chip/platform/raspberrypi/rp2350/hal/pin"
	"pkg.si-go.dev/chip/platform/raspberrypi/rp2350/hal/pio"
	"pkg.si-go.dev/drivers/worldsemi/ws2812"
)

var _ ws2812.Transport = (*Transport)(nil)

// program is the Pico SDK's ws2812.pio (T1 = 2, T2 = 5, T3 = 3), assembled:
//
//	.side_set 1
//	.wrap_target
//	0 bitloop: out x, 1        side 0 [2]  ; T3: low; stalls here when idle
//	1          jmp !x do_zero  side 1 [1]  ; T1: high
//	2 do_one:  jmp bitloop     side 1 [4]  ; T2: still high for a 1
//	3 do_zero: nop             side 0 [4]  ; T2: low for a 0
//	.wrap
//
// Every bit takes ten state machine cycles. With the FIFO empty the machine
// stalls on the OUT with the line low, so a stall means the frame is out.
var program = [...]uint16{
	0x6221, // out x, 1        side 0 [2]
	0x1123, // jmp !x, 3       side 1 [1]
	0x1400, // jmp 0           side 1 [4]
	0xa442, // nop             side 0 [4]
}

const (
	bitRate      = 800_000
	cyclesPerBit = 10

	// frameTimeoutPerByte bounds Transmit: ten times a byte's 10 µs on the
	// wire, plus frameTimeoutBase.
	frameTimeoutPerByte = 100 * time.Microsecond
	frameTimeoutBase    = 10 * time.Millisecond
)

// Config describes the wiring of the strip.
type Config struct {
	// PIO is the block whose state machine drives the strip.
	PIO pio.PIO

	// Pin is the strip's data line.
	Pin pin.Pin

	// DMA feeds the state machine with a DMA channel instead of the CPU.
	// New falls back to the CPU if no channel can be claimed.
	DMA bool
}

// Transport drives one strip from one PIO state machine.
type Transport struct {
	sm     pio.StateMachine
	offset uint8
	pin    pin.Pin

	dma   bool
	txDMA dma.Channel
}

// New loads the program into cfg.PIO, claims a state machine and leaves it
// running with the data line low. It returns hal.ErrBusy if the block has no
// free state machine or instruction memory.
func New(cfg Config) (*Transport, error) {
	p := cfg.PIO
	offset, err := p.AddProgram(program[:], -1)
	if err != nil {
		return nil, err
	}
	sm, ok := p.ClaimStateMachine()
	if !ok {
		p.RemoveProgram(offset, len(program))
		return nil, hal.ErrBusy
	}
	err = sm.Init(offset, pio.Config{
		ClockDivider:  pio.ClockDividerFor(bitRate * cyclesPerBit),
		WrapTarget:    0,
		Wrap:          uint8(len(program) - 1),
		SidesetBase:   uint8(cfg.Pin),
		SidesetCount:  1,
		OutShift:      pio.ShiftLeft, // from bit 31 down
		AutoPull:      true,
		PullThreshold: 8,
		FIFOJoin:      pio.JoinTX,
	})
	if err != nil {
		sm.Release()
		p.RemoveProgram(offset, len(program))
		return nil, err
	}
	sm.SetPins(uint8(cfg.Pin), 1, 0)
	sm.SetPinDirs(uint8(cfg.Pin), 1, true)
	p.InitPin(cfg.Pin)
	sm.SetEnabled(true)

	t := &Transport{sm: sm, offset: offset, pin: cfg.Pin}
	if cfg.DMA {
		t.initDMA()
	}
	return t, nil
}

func (t *Transport) initDMA() {
	ch, ok := dma.Claim()
	if !ok {
		return
	}
	// An 8-bit write to a peripheral register is replicated across all four
	// byte lanes, which puts each byte in bits 31:24, where OUT starts.
	if ch.Configure(dma.Config{Size: dma.Size8, IncrRead: true, DREQ: dma.DREQ(t.sm.TxDREQ())}) != nil {
		ch.Release()
		return
	}
	t.txDMA, t.dma = ch, true
}

// UsesDMA reports whether frames are sent by DMA.
func (t *Transport) UsesDMA() bool { return t.dma }

// Transmit sends buf and returns once its last bit is out and the line is
// low. It returns hal.ErrTimeout if the state machine stops draining its
// FIFO, and hal.ErrInvalidBuffer on a DMA bus error.
func (t *Transport) Transmit(buf []byte) error {
	if len(buf) == 0 {
		return nil
	}
	deadline := time.Now().Add(frameTimeoutBase + time.Duration(len(buf))*frameTimeoutPerByte)

	if t.dma {
		t.txDMA.Start(unsafe.Pointer(t.sm.TxFIFO()), unsafe.Pointer(&buf[0]), uint32(len(buf)))
		for t.txDMA.Busy() {
			if time.Now().After(deadline) {
				t.txDMA.Abort()
				return hal.ErrTimeout
			}
			runtime.Gosched()
		}
		if t.txDMA.Err() {
			return hal.ErrInvalidBuffer
		}
	} else {
		for _, b := range buf {
			for !t.sm.TryPut(uint32(b) << 24) {
				if time.Now().After(deadline) {
					return hal.ErrTimeout
				}
			}
		}
	}

	// The FIFO empties when the last byte moves into the shift register,
	// 10 µs before its last bit is out. Spin rather than yield so the stall
	// flag is cleared inside that window; the stall after the last bit sets
	// it again. (The idle state machine set it before this frame.)
	for !t.sm.TxEmpty() {
		if time.Now().After(deadline) {
			return hal.ErrTimeout
		}
	}
	t.sm.TxStalled()
	for !t.sm.TxStalled() {
		if time.Now().After(deadline) {
			return hal.ErrTimeout
		}
	}
	return nil
}

// Close stops the state machine, drives the line low from the CPU and
// releases the state machine, program and DMA channel.
func (t *Transport) Close() {
	if t.dma {
		t.txDMA.Abort()
		t.txDMA.Release()
		t.dma = false
	}
	p := t.sm.PIO()
	t.sm.Release()
	p.RemoveProgram(t.offset, len(program))
	t.pin.SetMode(pin.Output)
	t.pin.Low()
}
