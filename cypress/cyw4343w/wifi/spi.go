package wifi

import (
	"encoding/binary"
	"sync"
	"time"
)

// SPIHost carries gSPI transactions to the chip, as on the CYW43439 (the
// Raspberry Pi Pico W and Radio Module 2). gSPI is half duplex over one data
// line. Every call is one transaction: assert chip select, clock out cmd
// (most significant bit first), move the data, release chip select.
//
// Data travels in 32-bit words, each sent most significant bit first, with
// bytes packed into words little-endian: byte i of a buffer is bits
// 8*(i%4)..8*(i%4)+7 of word i/4. A length that is not a multiple of four is
// padded to whole words: Write sends zeros, Read discards the extra bytes.
//
// On the RP2040 and RP2350 the chip HAL's PIO half-duplex bus
// (pkg.si-go.dev/chip/arm/cortexm/platform/raspberrypi/<chip>/hal/pio/halfduplex)
// is an SPIHost.
type SPIHost interface {
	// Write sends cmd, then data.
	Write(cmd uint32, data []byte) error

	// Read sends cmd, then clocks in len(data) bytes.
	Read(cmd uint32, data []byte) error
}

// gSPI registers (function 0) and bits, from WHD's whd_spi.h.
const (
	spiBusControl            = 0x0000
	spiInterruptRegister     = 0x0004 // 16 bits
	spiInterruptEnable       = 0x0006 // 16 bits
	spiStatusRegister        = 0x0008 // 32 bits
	spiReadTestRegister      = 0x0014 // 32 bits, reads 0xFEEDBEAD
	spiReadWriteTestRegister = 0x0018 // 32 bits
	spiFrameControl          = 0x1000D

	spiReadTestValue = 0xFEEDBEAD

	// Bus control (byte 0 of spiBusControl).
	spiWordLength32       = 0x01
	spiHighSpeedMode      = 0x10
	spiInterruptPolarityH = 0x20
	spiWakeUp             = 0x80

	// spiResponseDelay is the number of padding bytes the chip sends before
	// the data of an F1 (backplane) read; byte 1 of spiBusControl.
	spiResponseDelay = 4

	// Status enable (byte 2 of spiBusControl).
	spiIntrWithStatus = 0x02

	// Interrupt register bits.
	spiDataUnavailable    = 0x0001
	spiF2F3FifoRdUnderflw = 0x0002
	spiF2F3FifoWrOverflow = 0x0004
	spiCommandError       = 0x0008
	spiDataError          = 0x0010
	spiF2PacketAvailable  = 0x0020
	spiF1Overflow         = 0x0080

	// Status register bits.
	spiStatusUnderflow     = 0x00000002
	spiStatusF2RxReady     = 0x00000020
	spiStatusF2PktAvail    = 0x00000100
	spiStatusF2PktLenMask  = 0x000FFE00
	spiStatusF2PktLenShift = 9

	// spiMaxBackplaneTransfer is the largest F1 transaction.
	spiMaxBackplaneTransfer = 64

	// spiMaxTransfer is the largest transaction the 11-bit length field
	// encodes (2048 is encoded as 0).
	spiMaxTransfer = 2048

	spiFeedbeadTimeout = 500 * time.Millisecond
	spiF2ReadyLoops    = 1000
)

// SPIBus reaches the chip over gSPI through an SPIHost.
type SPIBus[HostT SPIHost] struct {
	host HostT

	// word32 is set once the chip is switched from its reset 16-bit word
	// mode to 32-bit words.
	word32 bool

	// mu serializes transactions and the scratch buffers.
	mu sync.Mutex

	// value stages register values; f1 stages F1 reads, which carry
	// spiResponseDelay bytes of padding ahead of the data.
	value [4]byte
	f1    [spiResponseDelay + spiMaxBackplaneTransfer]byte
}

// NewSPIBus returns a gSPI transport over host. The chip must be powered up
// (WL_REG_ON high) with its gSPI interface selected before
// Cyw4343w.Initialize runs: it selects gSPI when the data line is low as
// WL_REG_ON rises. Hold WL_REG_ON low for at least 20 ms, raise it with the
// data line low and wait 250 ms before the first transaction.
func NewSPIBus[HostT SPIHost](host HostT) *SPIBus[HostT] {
	return &SPIBus[HostT]{host: host}
}

// spiCommand builds a gSPI command word.
func spiCommand(write bool, function busFunctionType, address uint32, length uint32) uint32 {
	cmd := uint32(1)<<30 | uint32(function&3)<<28 | (address&0x1FFFF)<<11 | length&0x7FF
	if write {
		cmd |= 1 << 31
	}
	return cmd
}

// swap16 exchanges the halves of a word, as the chip expects in 16-bit mode.
func swap16(v uint32) uint32 { return v<<16 | v>>16 }

func (b *SPIBus[HostT]) init() error {
	b.word32 = false

	// The first transactions after reset can be corrupted: read the test
	// register until it returns its fixed value.
	deadline := time.Now().Add(spiFeedbeadTimeout)
	for {
		v, err := b.readValue(busFunction, spiReadTestRegister, 4)
		if err != nil {
			return err
		}
		if v == spiReadTestValue {
			break
		}
		if time.Now().After(deadline) {
			return errBusNotResponding
		}
		time.Sleep(time.Millisecond)
	}

	// 32-bit little-endian words, high-speed mode (the output timing the
	// chip uses out of reset: clearing it moves the chip's output edge),
	// active-high interrupt, stay awake, 4-byte F1 response delay,
	// interrupt with status.
	err := b.writeValue(busFunction, spiBusControl, 4,
		spiWordLength32|spiHighSpeedMode|spiInterruptPolarityH|spiWakeUp|
			spiResponseDelay<<8|spiIntrWithStatus<<16)
	if err != nil {
		return err
	}
	b.word32 = true

	v, err := b.readValue(busFunction, spiReadTestRegister, 4)
	if err != nil {
		return err
	}
	if v != spiReadTestValue {
		return errBusNotResponding
	}

	// Clear stale error bits, then enable the interrupts the driver uses.
	err = b.writeValue(busFunction, spiInterruptRegister, 1,
		spiDataUnavailable|spiCommandError|spiDataError|spiF1Overflow)
	if err != nil {
		return err
	}
	return b.writeValue(busFunction, spiInterruptEnable, 2,
		spiF2F3FifoRdUnderflw|spiF2F3FifoWrOverflow|spiCommandError|spiDataError|
			spiF2PacketAvailable|spiF1Overflow)
}

func (b *SPIBus[HostT]) enableWLAN() error { return nil }

func (b *SPIBus[HostT]) chipIDAddress() (uint32, error) { return chipcommonBaseAddress, nil }

func (b *SPIBus[HostT]) wlanReady() (bool, error) {
	status, err := b.readValue(busFunction, spiStatusRegister, 4)
	if err != nil {
		return false, err
	}
	return status&spiStatusF2RxReady != 0, nil
}

func (b *SPIBus[HostT]) pendingInterrupts() (bool, error) {
	irq, err := b.readValue(busFunction, spiInterruptRegister, 2)
	if err != nil {
		return false, err
	}
	if irq != 0 {
		if err = b.writeValue(busFunction, spiInterruptRegister, 2, irq); err != nil {
			return false, err
		}
	}
	return irq&spiF2PacketAvailable != 0, nil
}

func (b *SPIBus[HostT]) frameLength() (uint32, bool, error) {
	var status uint32
	for {
		var err error
		status, err = b.readValue(busFunction, spiStatusRegister, 4)
		if err != nil {
			return 0, true, err
		}
		// All ones means the chip is not ready to answer yet.
		if status != 0xFFFFFFFF {
			break
		}
	}
	if status&spiStatusF2PktAvail == 0 {
		return 0, true, nil
	}
	length := (status & spiStatusF2PktLenMask) >> spiStatusF2PktLenShift
	if length == 0 || status&spiStatusUnderflow != 0 {
		b.abortRead()
		return 0, true, nil
	}
	return length, true, nil
}

func (b *SPIBus[HostT]) abortRead() {
	_ = b.writeValue(backplaneFunction, spiFrameControl, 1, 1)
}

func (b *SPIBus[HostT]) saveRestore() error { return nil }

func (b *SPIBus[HostT]) sleepPullUps() bool { return false }

func (b *SPIBus[HostT]) readValue(function busFunctionType, address uint32, length uint8) (uint32, error) {
	length = min(4, length)
	b.mu.Lock()
	var v uint32
	var err error
	if function == backplaneFunction {
		buf := b.f1[:spiResponseDelay+4]
		err = b.host.Read(spiCommand(false, function, address, uint32(length)), buf)
		v = binary.LittleEndian.Uint32(buf[spiResponseDelay:])
	} else {
		cmd := spiCommand(false, function, address, uint32(length))
		if !b.word32 {
			cmd = swap16(cmd)
		}
		err = b.host.Read(cmd, b.value[:])
		v = binary.LittleEndian.Uint32(b.value[:])
		if !b.word32 {
			v = swap16(v)
		}
	}
	b.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if length < 4 {
		v &= 1<<(8*uint32(length)) - 1
	}
	return v, nil
}

func (b *SPIBus[HostT]) writeValue(function busFunctionType, address uint32, length uint8, value uint32) error {
	length = min(4, length)
	cmd := spiCommand(true, function, address, uint32(length))
	if !b.word32 {
		cmd = swap16(cmd)
		value = swap16(value)
	}
	b.mu.Lock()
	binary.LittleEndian.PutUint32(b.value[:], value)
	err := b.host.Write(cmd, b.value[:])
	b.mu.Unlock()
	return err
}

func (b *SPIBus[HostT]) readBytes(function busFunctionType, address uint32, data []byte) error {
	if function != backplaneFunction {
		if len(data) > spiMaxTransfer {
			return ErrBadArgument
		}
		b.mu.Lock()
		err := b.host.Read(spiCommand(false, function, address, uint32(len(data))), data)
		b.mu.Unlock()
		return err
	}

	// F1 reads carry the response delay and are limited in size: stage them.
	for len(data) > 0 {
		n := min(len(data), spiMaxBackplaneTransfer)
		b.mu.Lock()
		buf := b.f1[:spiResponseDelay+n]
		err := b.host.Read(spiCommand(false, function, address, uint32(n)), buf)
		copy(data[:n], buf[spiResponseDelay:])
		b.mu.Unlock()
		if err != nil {
			return err
		}
		data = data[n:]
		address += uint32(n)
	}
	return nil
}

func (b *SPIBus[HostT]) writeBytes(function busFunctionType, address uint32, data []byte) error {
	switch function {
	case backplaneFunction:
		for len(data) > 0 {
			n := min(len(data), spiMaxBackplaneTransfer)
			b.mu.Lock()
			err := b.host.Write(spiCommand(true, function, address, uint32(n)), data[:n])
			b.mu.Unlock()
			if err != nil {
				return err
			}
			data = data[n:]
			address += uint32(n)
		}
		return nil
	case wlanFunction:
		if len(data) > spiMaxTransfer {
			return ErrBadArgument
		}
		b.mu.Lock()
		// Wait for the chip's F2 receive FIFO to accept a frame.
		for i := 0; ; i++ {
			err := b.host.Read(spiCommand(false, busFunction, spiStatusRegister, 4), b.value[:])
			if err != nil {
				b.mu.Unlock()
				return err
			}
			if binary.LittleEndian.Uint32(b.value[:])&spiStatusF2RxReady != 0 {
				break
			}
			if i >= spiF2ReadyLoops {
				b.mu.Unlock()
				return errTimeout
			}
		}
		err := b.host.Write(spiCommand(true, function, address, uint32(len(data))), data)
		b.mu.Unlock()
		return err
	default:
		b.mu.Lock()
		err := b.host.Write(spiCommand(true, function, address, uint32(len(data))), data)
		b.mu.Unlock()
		return err
	}
}
