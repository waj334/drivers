// Package ws2812 drives strips of WorldSemi WS2812, WS2812B, WS2813 and
// compatible single-wire addressable LEDs (SK6812 RGB and RGBW, the
// "NeoPixel" family).
//
// Device converts pixels into the strip's byte order in a caller-supplied
// buffer and hands the bytes to a Transport, which produces the 800 kHz
// waveform. Device is parameterized over the transport so every call
// monomorphizes into a direct static call. This package provides an SPI
// transport that works on any pkg.si-go.dev/chip/core/hal/spi bus;
// peripheral-specific transports live in subpackages.
package ws2812

import (
	"time"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/drivers/core/primitives/color"
)

// DefaultResetTime is the latch gap Device leaves between frames when
// Config.ResetTime is zero. It covers both the original WS2812 (50 µs) and
// the WS2812B-V5, WS2813 and SK6812 (280 µs).
const DefaultResetTime = 300 * time.Microsecond

// Order is the sequence in which a strip expects the three color bytes of
// each pixel. RGBW strips send W after them.
type Order uint8

const (
	OrderGRB Order = iota // WS2812, WS2812B, WS2813, SK6812 (the zero value)
	OrderRGB
	OrderRBG
	OrderGBR
	OrderBRG
	OrderBGR
)

// orderIndex gives the byte positions of R, G and B for each Order.
var orderIndex = [...][3]uint8{
	OrderGRB: {1, 0, 2},
	OrderRGB: {0, 1, 2},
	OrderRBG: {0, 2, 1},
	OrderGBR: {2, 0, 1},
	OrderBRG: {1, 2, 0},
	OrderBGR: {2, 1, 0},
}

// Config configures a Device.
type Config struct {
	// Order is the strip's color byte order. The zero value is OrderGRB.
	Order Order

	// RGBW selects four-channel strips (SK6812 RGBW).
	RGBW bool

	// ResetTime is the low time between frames that makes the strip latch
	// what it received. Zero selects DefaultResetTime.
	ResetTime time.Duration

	// Buffer holds one frame in the strip's byte order: at least 3 bytes per
	// pixel, or 4 with RGBW. Device keeps it; do not use it elsewhere.
	Buffer []byte
}

// Device is a strip driven through a Transport.
type Device[T Transport] struct {
	t          T
	buf        []byte
	idx        [3]uint8
	bpp        uint8
	brightness uint8
	reset      time.Duration
	ready      time.Time // the strip has latched once time reaches this
}

// New returns a Device that sends frames through t. Brightness starts at 255.
func New[T Transport](t T, cfg Config) (*Device[T], error) {
	if int(cfg.Order) >= len(orderIndex) || cfg.ResetTime < 0 {
		return nil, hal.ErrInvalidConfig
	}
	d := &Device[T]{
		t:          t,
		buf:        cfg.Buffer,
		idx:        orderIndex[cfg.Order],
		bpp:        3,
		brightness: 255,
		reset:      cfg.ResetTime,
	}
	if cfg.RGBW {
		d.bpp = 4
	}
	if d.reset == 0 {
		d.reset = DefaultResetTime
	}
	return d, nil
}

// Len returns the number of pixels the buffer holds.
func (d *Device[T]) Len() int { return len(d.buf) / int(d.bpp) }

// SetBrightness scales every channel of later frames by b/255.
func (d *Device[T]) SetBrightness(b uint8) { d.brightness = b }

// Brightness returns the current brightness.
func (d *Device[T]) Brightness() uint8 { return d.brightness }

// Write sends px as one frame, waiting first for the previous frame to
// latch. The white channel is sent only to RGBW strips; convert a
// color.Color with its RGBW or RGBWExtractWhite method. Write returns
// hal.ErrInvalidBuffer if px does not fit in the buffer.
func (d *Device[T]) Write(px []color.RGBW) error {
	n := len(px) * int(d.bpp)
	if n > len(d.buf) {
		return hal.ErrInvalidBuffer
	}
	d.encode(px)
	if wait := time.Until(d.ready); wait > 0 {
		time.Sleep(wait)
	}
	err := d.t.Transmit(d.buf[:n])
	d.ready = time.Now().Add(d.reset)
	return err
}

func (d *Device[T]) encode(px []color.RGBW) {
	bpp := int(d.bpp)
	for i, c := range px {
		c = c.Scale8(d.brightness)
		p := d.buf[i*bpp : i*bpp+bpp]
		p[d.idx[0]] = c.R
		p[d.idx[1]] = c.G
		p[d.idx[2]] = c.B
		if bpp == 4 {
			p[3] = c.W
		}
	}
}
