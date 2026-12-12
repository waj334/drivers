package ws2812

import (
	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/spi"
)

// SPIFrequency is the SCK rate the SPI transport asks for: three SPI bits
// per strip bit give the strip's 800 kHz bit rate.
const SPIFrequency = 2_400_000

// The strip's timing (T0H 0.25-0.55 µs, T1H 0.65-0.95 µs) holds for SPI bit
// periods between these rates.
const (
	spiMinFrequency = 2_100_000
	spiMaxFrequency = 3_000_000
)

// spiNibble expands four strip bits into twelve SPI bits: 0 becomes 100
// (high one SPI bit, about 0.42 µs) and 1 becomes 110 (about 0.83 µs).
var spiNibble = func() (t [16]uint16) {
	for n := range t {
		for bit := 3; bit >= 0; bit-- {
			code := uint16(0b100)
			if n&(1<<bit) != 0 {
				code = 0b110
			}
			t[n] = t[n]<<3 | code
		}
	}
	return
}()

// SPI is a Transport that encodes the waveform on the MOSI line of an SPI
// bus, so it works on any controller with a pkg.si-go.dev/chip/core/hal/spi
// implementation. Connect only MOSI to the strip; SCK and MISO are unused.
//
// The bus must send a whole frame without pausing between bytes for more
// than a few microseconds, which in practice means a FIFO or DMA-backed
// controller, and its MOSI must idle low. Only the MOSI waveform matters,
// so the caller picks the SPI mode that sends bytes back to back on its
// controller: the PL022 of the RP2040 and RP2350, for one, pauses between
// bytes with CPHA=0 and needs Mode1 or Mode3.
//
// Transmit returns when the bus's Write does. A controller whose Write
// returns with bytes still in its FIFO shortens the following latch gap by
// that FIFO's drain time (about 3.3 µs per byte), which DefaultResetTime
// absorbs.
type SPI[S spi.SPI] struct {
	bus     S
	scratch []byte
}

// NewSPI sets bus to SPIFrequency, leaving its mode as configured, and
// returns a transport using scratch for the encoded frame: three bytes for
// each byte Device sends (9 per RGB pixel, 12 per RGBW pixel). It returns
// hal.ErrInvalidConfig if the controller cannot run close enough to
// SPIFrequency.
func NewSPI[S spi.SPI](bus S, scratch []byte) (*SPI[S], error) {
	hz, err := bus.SetFrequency(SPIFrequency)
	if err != nil {
		return nil, err
	}
	if hz < spiMinFrequency || hz > spiMaxFrequency {
		return nil, hal.ErrInvalidConfig
	}
	return &SPI[S]{bus: bus, scratch: scratch}, nil
}

// Transmit encodes buf into the scratch buffer and writes it to the bus. It
// returns hal.ErrInvalidBuffer if the scratch buffer is shorter than
// 3*len(buf).
func (s *SPI[S]) Transmit(buf []byte) error {
	n := 3 * len(buf)
	if n > len(s.scratch) {
		return hal.ErrInvalidBuffer
	}
	out := s.scratch[:n]
	for i, b := range buf {
		v := uint32(spiNibble[b>>4])<<12 | uint32(spiNibble[b&0xF])
		out[3*i] = byte(v >> 16)
		out[3*i+1] = byte(v >> 8)
		out[3*i+2] = byte(v)
	}
	_, err := s.bus.Write(out)
	return err
}
