// Package xbeetest provides a scripted XBee module for host tests: it
// implements uart.UART and spi.SPI (with nSSEL and nATTN pins) and calls a
// script for every API frame the host sends.
package xbeetest

import (
	"errors"
	"sync"

	"pkg.si-go.dev/chip/core/hal/pin"
	"pkg.si-go.dev/chip/core/hal/spi"
)

// Module is a fake XBee. Script is called with each frame's data (API
// identifier first) the host writes; it typically calls Emit.
type Module struct {
	mu      sync.Mutex
	Escaped bool
	Script  func(m *Module, frame []byte)
	// ReadChunk limits each UART Read and Buffered to fragment frames
	// (0 = unlimited).
	ReadChunk int
	// TransferErr, when set, fails the next SPI transfer.
	TransferErr error

	in       parser
	out      []byte
	Received [][]byte

	CS, ATTN *Pin
	// CSLowDuringTransfer counts transfers clocked with nSSEL low.
	CSLowDuringTransfer int
	Transfers           int
}

// New returns a module. escaped selects API mode 2 framing for UART.
func New(escaped bool) *Module {
	m := &Module{Escaped: escaped}
	m.in.escaped = escaped
	m.CS = &Pin{level: true}
	m.ATTN = &Pin{module: m}
	return m
}

// Encode returns the wire form of a frame.
func Encode(data []byte, escaped bool) []byte {
	var sum byte
	out := []byte{0x7E}
	put := func(b byte) {
		if escaped && (b == 0x7E || b == 0x7D || b == 0x11 || b == 0x13) {
			out = append(out, 0x7D, b^0x20)
			return
		}
		out = append(out, b)
	}
	put(byte(len(data) >> 8))
	put(byte(len(data)))
	for _, b := range data {
		sum += b
		put(b)
	}
	put(0xFF - sum)
	return out
}

// Emit queues a frame for the host.
func (m *Module) Emit(data []byte) { m.out = append(m.out, Encode(data, m.Escaped)...) }

// EmitRaw queues raw bytes (idle filler, corrupt frames).
func (m *Module) EmitRaw(b ...byte) { m.out = append(m.out, b...) }

// Lock and Unlock guard scripted state from the test goroutine.
func (m *Module) Lock()   { m.mu.Lock() }
func (m *Module) Unlock() { m.mu.Unlock() }

// Pending reports how many bytes the module still has to send.
func (m *Module) Pending() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.out) }

func (m *Module) hostByte(b byte) {
	if f := m.in.feed(b); f != nil {
		cp := append([]byte(nil), f...)
		m.Received = append(m.Received, cp)
		if m.Script != nil {
			m.Script(m, cp)
		}
	}
}

// --- uart.UART ---

func (m *Module) Read(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.out)
	if m.ReadChunk > 0 && n > m.ReadChunk {
		n = m.ReadChunk
	}
	n = copy(p, m.out[:n])
	m.out = m.out[n:]
	return n, nil
}

func (m *Module) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range p {
		m.hostByte(b)
	}
	return len(p), nil
}

func (m *Module) WriteString(s string) (int, error) { return m.Write([]byte(s)) }

func (m *Module) Buffered() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ReadChunk > 0 && len(m.out) > m.ReadChunk {
		return m.ReadChunk
	}
	return len(m.out)
}

func (m *Module) Flush() error                { return nil }
func (m *Module) SetBaudRate(hz uint32) error { return nil }

// --- spi.SPI ---

// ErrTransfer is a convenient TransferErr value.
var ErrTransfer = errors.New("xbeetest: transfer failed")

func (m *Module) Transfer(tx, rx []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Transfers++
	if !m.CS.level {
		m.CSLowDuringTransfer++
	}
	if err := m.TransferErr; err != nil {
		m.TransferErr = nil
		return err
	}
	n := len(tx)
	if len(rx) > n {
		n = len(rx)
	}
	for i := 0; i < n; i++ {
		var out byte
		if len(m.out) > 0 {
			out, m.out = m.out[0], m.out[1:]
		}
		if i < len(rx) {
			rx[i] = out
		}
		var in byte
		if i < len(tx) {
			in = tx[i]
		}
		m.hostByte(in)
	}
	return nil
}

// SPIBus adapts Module to spi.SPI (whose Read and Write clock the bus).
type SPIBus struct{ M *Module }

func (b SPIBus) Transfer(tx, rx []byte) error           { return b.M.Transfer(tx, rx) }
func (b SPIBus) Write(p []byte) (int, error)            { return len(p), b.M.Transfer(p, nil) }
func (b SPIBus) Read(p []byte) (int, error)             { return len(p), b.M.Transfer(nil, p) }
func (b SPIBus) SetMode(spi.Mode) error                 { return nil }
func (b SPIBus) SetFrequency(hz uint32) (uint32, error) { return hz, nil }

var _ spi.SPI = SPIBus{}

// Pin is a fake GPIO. The nATTN pin reads low while the module has bytes
// to send.
type Pin struct {
	level  bool
	mode   pin.Mode
	pull   pin.PullMode
	module *Module
}

func (p *Pin) High()       { p.Set(true) }
func (p *Pin) Low()        { p.Set(false) }
func (p *Pin) Toggle()     { p.Set(!p.level) }
func (p *Pin) Set(on bool) { p.level = on }
func (p *Pin) Get() bool {
	if p.module != nil {
		p.module.mu.Lock()
		defer p.module.mu.Unlock()
		return len(p.module.out) == 0
	}
	return p.level
}
func (p *Pin) SetMode(m pin.Mode)                                   { p.mode = m }
func (p *Pin) GetMode() pin.Mode                                    { return p.mode }
func (p *Pin) SetOutputMode(pin.OutputMode)                         {}
func (p *Pin) GetOutputMode() pin.OutputMode                        { return 0 }
func (p *Pin) SetSpeedMode(pin.SpeedMode)                           {}
func (p *Pin) GetSpeedMode() pin.SpeedMode                          { return 0 }
func (p *Pin) SetPullMode(m pin.PullMode)                           { p.pull = m }
func (p *Pin) GetPullMode() pin.PullMode                            { return p.pull }
func (p *Pin) SetInterrupt(pin.IRQMode, pin.InterruptHandler[*Pin]) {}
func (p *Pin) ClearInterrupt()                                      {}

var _ pin.Pin[*Pin] = (*Pin)(nil)

// IsHigh reports the pin's driven level.
func (p *Pin) IsHigh() bool { return p.level }

// parser is the module's own frame parser (independent of the driver's).
type parser struct {
	escaped bool
	buf     []byte
	esc     bool
	started bool
}

func (p *parser) feed(b byte) []byte {
	// In API mode 1, 0x7E inside a frame is data.
	if b == 0x7E && (p.escaped || !p.started) {
		p.buf, p.started, p.esc = p.buf[:0], true, false
		return nil
	}
	if !p.started {
		return nil
	}
	if p.escaped {
		if b == 0x7D {
			p.esc = true
			return nil
		}
		if p.esc {
			b ^= 0x20
			p.esc = false
		}
	}
	p.buf = append(p.buf, b)
	if len(p.buf) >= 2 {
		n := int(p.buf[0])<<8 | int(p.buf[1])
		if len(p.buf) == 2+n+1 {
			p.started = false
			var sum byte
			for _, c := range p.buf[2:] {
				sum += c
			}
			if sum != 0xFF {
				return nil
			}
			return p.buf[2 : 2+n]
		}
	}
	return nil
}
