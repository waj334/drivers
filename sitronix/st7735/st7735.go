// Package st7735 implements a generic, zero-allocation 4-wire SPI display
// driver for Sitronix ST7735, ST7735R, and ST7735S TFT/IPS LCD controllers
// (such as the 0.96" 160x80 IPS panel on the Waveshare RP2040-LCD-0.96, 1.44"
// 128x128 panels, and 1.8" 128x160 panels).
//
// All bus, GPIO, and optional PWM backlight operations are parameterized over
// pkg.si-go.dev/chip/core/hal/* interfaces so every call monomorphizes into a
// direct static call with zero interface dispatch.
package st7735

import (
	"time"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/pin"
	"pkg.si-go.dev/chip/core/hal/pwm"
	"pkg.si-go.dev/chip/core/hal/spi"
	"pkg.si-go.dev/drivers/core/display"
)

// Rotation selects one of the four 90-degree panel orientations.
type Rotation uint8

const (
	// Rotation0 is native portrait (NativeWidth x NativeHeight).
	Rotation0 Rotation = 0
	// Rotation90 is landscape rotated 90 degrees clockwise (NativeHeight x NativeWidth).
	Rotation90 Rotation = 1
	// Rotation180 is inverted portrait (NativeWidth x NativeHeight).
	Rotation180 Rotation = 2
	// Rotation270 is landscape rotated 270 degrees clockwise (NativeHeight x NativeWidth).
	Rotation270 Rotation = 3
)

// ST7735 / MIPI DCS command opcodes.
const (
	cmdNOP     byte = 0x00
	cmdSWRESET byte = 0x01
	cmdSLPIN   byte = 0x10
	cmdSLPOUT  byte = 0x11
	cmdNORON   byte = 0x13
	cmdINVOFF  byte = 0x20
	cmdINVON   byte = 0x21
	cmdDISPOFF byte = 0x28
	cmdDISPON  byte = 0x29
	cmdCASET   byte = 0x2A
	cmdRASET   byte = 0x2B
	cmdRAMWR   byte = 0x2C
	cmdMADCTL  byte = 0x36
	cmdCOLMOD  byte = 0x3A
	cmdFRMCTR1 byte = 0xB1
	cmdFRMCTR2 byte = 0xB2
	cmdFRMCTR3 byte = 0xB3
	cmdINVCTR  byte = 0xB4
	cmdPWCTR1  byte = 0xC0
	cmdPWCTR2  byte = 0xC1
	cmdPWCTR3  byte = 0xC2
	cmdPWCTR4  byte = 0xC3
	cmdPWCTR5  byte = 0xC4
	cmdVMCTR1  byte = 0xC5
	cmdGMCTRP1 byte = 0xE0
	cmdGMCTRN1 byte = 0xE1

	madctlMY  byte = 0x80 // Row address order
	madctlMX  byte = 0x40 // Column address order
	madctlMV  byte = 0x20 // Row/column exchange
	madctlBGR byte = 0x08 // BGR subpixel filter order

	colmod16Bit byte = 0x05 // 16-bit/pixel (RGB565)
)

// Geometry describes the physical glass dimensions, controller GRAM offsets,
// subpixel ordering, and inversion requirement of an ST7735 panel variant.
type Geometry struct {
	NativeWidth  uint16 // Native portrait width (e.g. 80 for 0.96" IPS, 128 for 1.8")
	NativeHeight uint16 // Native portrait height (e.g. 160 for 0.96"/1.8", 128 for 1.44")
	ColOffset    uint16 // Portrait column start offset in ST7735 132x162 GRAM
	RowOffset    uint16 // Portrait row start offset in ST7735 132x162 GRAM
	BGR          bool   // Panel uses BGR subpixel ordering (true on 0.96" IPS & 1.44")
	Invert       bool   // Panel requires display inversion ON (true on IPS panels)
}

var (
	// Preset096IPS80x160 describes the 0.96" 80x160 ST7735S IPS LCD module
	// (used on the Waveshare RP2040-LCD-0.96 and Waveshare Pico-LCD-0.96).
	Preset096IPS80x160 = Geometry{
		NativeWidth:  80,
		NativeHeight: 160,
		ColOffset:    26,
		RowOffset:    1,
		BGR:          true,
		Invert:       true,
	}

	// Preset144TFT128x128 describes standard 1.44" 128x128 ST7735R TFT panels.
	Preset144TFT128x128 = Geometry{
		NativeWidth:  128,
		NativeHeight: 128,
		ColOffset:    2,
		RowOffset:    3,
		BGR:          true,
		Invert:       false,
	}

	// Preset180TFT128x160 describes standard 1.8" 128x160 ST7735R TFT panels.
	Preset180TFT128x160 = Geometry{
		NativeWidth:  128,
		NativeHeight: 160,
		ColOffset:    0,
		RowOffset:    0,
		BGR:          false,
		Invert:       false,
	}
)

// NoPWM is a zero-cost placeholder pwm.Channel used when backlight control is
// either digital GPIO on/off or omitted.
type NoPWM struct{}

func (NoPWM) Enable(bool)                       {}
func (NoPWM) Enabled() bool                     { return false }
func (NoPWM) Max() uint32                       { return 0 }
func (NoPWM) Set(uint32)                        {}
func (NoPWM) Duty() uint32                      { return 0 }
func (NoPWM) SetDuty(_, denom uint32) error     { return checkDenom(denom) }
func (NoPWM) SetPulseWidth(time.Duration) error { return nil }
func (NoPWM) Frequency() uint32                 { return 0 }
func (NoPWM) Period() time.Duration             { return 0 }

func checkDenom(denom uint32) error {
	if denom == 0 {
		return hal.ErrInvalidParameter
	}
	return nil
}

var _ pwm.Channel = NoPWM{}

// Config configures an ST7735 display instance.
type Config[PinT pin.Pin[PinT], PWMT pwm.Channel] struct {
	// CS is the active-low SPI chip select pin (required).
	CS PinT
	// DC is the Data/Command select pin: Low = command, High = data (required).
	DC PinT

	// RST is the optional active-low hardware reset pin (valid when HasRST is true).
	RST    PinT
	HasRST bool

	// BL is the optional digital GPIO backlight pin (valid when HasBL is true
	// and HasBLPWM is false).
	BL          PinT
	HasBL       bool
	BLActiveLow bool

	// BLPWM is the optional PWM channel driving the backlight for 0..100%
	// brightness control (valid when HasBLPWM is true).
	BLPWM    PWMT
	HasBLPWM bool

	// Geometry specifies the panel resolution, GRAM offsets, BGR order, and
	// inversion mode. If NativeWidth or NativeHeight is 0, Preset096IPS80x160
	// is used.
	Geometry Geometry

	// Rotation sets the initial display orientation.
	Rotation Rotation
}

// burstPixels is the fixed chunk capacity (128 pixels = 256 bytes) used to
// stream pixel format conversions and solid fills with zero heap allocations.
const burstPixels = 128

// Device drives an ST7735/ST7735R/ST7735S LCD over 4-wire SPI.
type Device[SPIT spi.SPI, PinT pin.Pin[PinT], PWMT pwm.Channel] struct {
	bus SPIT
	cfg Config[PinT, PWMT]

	width    int
	height   int
	colStart uint16
	rowStart uint16

	cmdBuf   [16]byte
	burstBuf [burstPixels * 2]byte
}

var _ display.FlushDisplay = (*Device[spi.SPI, dummyPin, NoPWM])(nil)

// dummyPin exists solely for the compile-time display.FlushDisplay assertion.
type dummyPin uint8

func (dummyPin) High()                                                    {}
func (dummyPin) Low()                                                     {}
func (dummyPin) Toggle()                                                  {}
func (dummyPin) Set(bool)                                                 {}
func (dummyPin) Get() bool                                                { return false }
func (dummyPin) SetMode(pin.Mode)                                         {}
func (dummyPin) GetMode() pin.Mode                                        { return 0 }
func (dummyPin) SetOutputMode(pin.OutputMode)                             {}
func (dummyPin) GetOutputMode() pin.OutputMode                            { return 0 }
func (dummyPin) SetSpeedMode(pin.SpeedMode)                               {}
func (dummyPin) GetSpeedMode() pin.SpeedMode                              { return 0 }
func (dummyPin) SetPullMode(pin.PullMode)                                 {}
func (dummyPin) GetPullMode() pin.PullMode                                { return 0 }
func (dummyPin) SetInterrupt(pin.IRQMode, pin.InterruptHandler[dummyPin]) {}
func (dummyPin) ClearInterrupt()                                          {}

// New creates an ST7735 display driver without PWM backlight dimming (using
// either digital GPIO backlight control or an externally wired backlight).
func New[SPIT spi.SPI, PinT pin.Pin[PinT]](bus SPIT, cfg Config[PinT, NoPWM]) *Device[SPIT, PinT, NoPWM] {
	return NewWithPWM(bus, cfg)
}

// NewWithPWM creates an ST7735 display driver with optional hardware PWM
// backlight brightness control.
func NewWithPWM[SPIT spi.SPI, PinT pin.Pin[PinT], PWMT pwm.Channel](bus SPIT, cfg Config[PinT, PWMT]) *Device[SPIT, PinT, PWMT] {
	if cfg.Geometry.NativeWidth == 0 || cfg.Geometry.NativeHeight == 0 {
		cfg.Geometry = Preset096IPS80x160
	}
	cfg.Rotation &= 3
	d := &Device[SPIT, PinT, PWMT]{
		bus: bus,
		cfg: cfg,
	}
	d.updateGeometry()
	return d
}

func (d *Device[SPIT, PinT, PWMT]) updateGeometry() {
	g := d.cfg.Geometry
	switch d.cfg.Rotation & 3 {
	case Rotation90, Rotation270:
		d.width = int(g.NativeHeight)
		d.height = int(g.NativeWidth)
		d.colStart = g.RowOffset
		d.rowStart = g.ColOffset
	default:
		d.width = int(g.NativeWidth)
		d.height = int(g.NativeHeight)
		d.colStart = g.ColOffset
		d.rowStart = g.RowOffset
	}
}

func (d *Device[SPIT, PinT, PWMT]) madctlByte() byte {
	var m byte
	switch d.cfg.Rotation & 3 {
	case Rotation0:
		m = madctlMX | madctlMY
	case Rotation90:
		m = madctlMY | madctlMV
	case Rotation180:
		m = 0
	case Rotation270:
		m = madctlMX | madctlMV
	}
	if d.cfg.Geometry.BGR {
		m |= madctlBGR
	}
	return m
}

// Width returns the active logical display width in pixels for the current rotation.
func (d *Device[SPIT, PinT, PWMT]) Width() int { return d.width }

// Height returns the active logical display height in pixels for the current rotation.
func (d *Device[SPIT, PinT, PWMT]) Height() int { return d.height }

// Bounds returns the full logical display bounds (0, 0, Width, Height).
func (d *Device[SPIT, PinT, PWMT]) Bounds() display.Rect {
	return display.Rect{X: 0, Y: 0, W: d.width, H: d.height}
}

// Format returns the native pixel format of the ST7735 panel (RGB565).
func (d *Device[SPIT, PinT, PWMT]) Format() display.PixelFormat {
	return display.RGB565
}

// Rotation returns the active display orientation.
func (d *Device[SPIT, PinT, PWMT]) Rotation() Rotation {
	return d.cfg.Rotation
}

// Init configures the control pins, performs hardware and software reset, loads
// the ST7735R/ST7735S power/frame-rate/gamma/pixel-format registers, applies
// orientation and inversion settings, and enables display output.
func (d *Device[SPIT, PinT, PWMT]) Init() error {
	d.cfg.CS.High()
	d.cfg.CS.SetMode(pin.Output)

	d.cfg.DC.High()
	d.cfg.DC.SetMode(pin.Output)

	if d.cfg.HasRST {
		d.cfg.RST.High()
		d.cfg.RST.SetMode(pin.Output)
	}
	if d.cfg.HasBL && !d.cfg.HasBLPWM {
		d.setBLPin(false)
		d.cfg.BL.SetMode(pin.Output)
	}

	if err := d.Reset(); err != nil {
		return err
	}
	if err := d.writeCmd(cmdSWRESET); err != nil {
		return err
	}
	time.Sleep(150 * time.Millisecond)

	if err := d.SleepOut(); err != nil {
		return err
	}

	// Frame rate control (normal, idle, partial modes).
	if err := d.writeCmdBytes(cmdFRMCTR1, 0x01, 0x2C, 0x2D); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdFRMCTR2, 0x01, 0x2C, 0x2D); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdFRMCTR3, 0x01, 0x2C, 0x2D, 0x01, 0x2C, 0x2D); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdINVCTR, 0x07); err != nil {
		return err
	}

	// Power and VCOM control.
	if err := d.writeCmdBytes(cmdPWCTR1, 0xA2, 0x02, 0x84); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdPWCTR2, 0xC5); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdPWCTR3, 0x0A, 0x00); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdPWCTR4, 0x8A, 0x2A); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdPWCTR5, 0x8A, 0xEE); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdVMCTR1, 0x0E); err != nil {
		return err
	}

	// 16-bit RGB565 pixel format.
	if err := d.writeCmdBytes(cmdCOLMOD, colmod16Bit); err != nil {
		return err
	}

	// Positive and negative gamma correction curves.
	if err := d.writeCmdBytes(cmdGMCTRP1,
		0x02, 0x1C, 0x07, 0x12, 0x37, 0x32, 0x29, 0x2D,
		0x29, 0x25, 0x2B, 0x39, 0x00, 0x01, 0x03, 0x10,
	); err != nil {
		return err
	}
	if err := d.writeCmdBytes(cmdGMCTRN1,
		0x03, 0x1D, 0x07, 0x06, 0x2E, 0x2C, 0x29, 0x2D,
		0x2E, 0x2E, 0x37, 0x3F, 0x00, 0x00, 0x02, 0x10,
	); err != nil {
		return err
	}

	if err := d.SetRotation(d.cfg.Rotation); err != nil {
		return err
	}
	if err := d.SetInvert(d.cfg.Geometry.Invert); err != nil {
		return err
	}

	if err := d.writeCmd(cmdNORON); err != nil {
		return err
	}
	time.Sleep(10 * time.Millisecond)

	if err := d.DisplayOn(); err != nil {
		return err
	}
	time.Sleep(20 * time.Millisecond)

	return nil
}

// Reset pulses the hardware RST pin low when configured.
func (d *Device[SPIT, PinT, PWMT]) Reset() error {
	if !d.cfg.HasRST {
		return nil
	}
	d.cfg.RST.High()
	time.Sleep(5 * time.Millisecond)
	d.cfg.RST.Low()
	time.Sleep(20 * time.Millisecond)
	d.cfg.RST.High()
	time.Sleep(120 * time.Millisecond)
	return nil
}

// SleepOut exits sleep mode and waits for the internal booster/oscillator to stabilize.
func (d *Device[SPIT, PinT, PWMT]) SleepOut() error {
	if err := d.writeCmd(cmdSLPOUT); err != nil {
		return err
	}
	time.Sleep(120 * time.Millisecond)
	return nil
}

// SleepIn enters low-power sleep mode.
func (d *Device[SPIT, PinT, PWMT]) SleepIn() error {
	if err := d.writeCmd(cmdSLPIN); err != nil {
		return err
	}
	time.Sleep(5 * time.Millisecond)
	return nil
}

// DisplayOn enables frame memory scanout to the LCD glass.
func (d *Device[SPIT, PinT, PWMT]) DisplayOn() error {
	return d.writeCmd(cmdDISPON)
}

// DisplayOff blanks the LCD glass while preserving GRAM contents.
func (d *Device[SPIT, PinT, PWMT]) DisplayOff() error {
	return d.writeCmd(cmdDISPOFF)
}

// SetInvert enables or disables panel color inversion (IPS panels require true).
func (d *Device[SPIT, PinT, PWMT]) SetInvert(invert bool) error {
	d.cfg.Geometry.Invert = invert
	if invert {
		return d.writeCmd(cmdINVON)
	}
	return d.writeCmd(cmdINVOFF)
}

// SetRotation updates MADCTL and logical bounds/GRAM offsets for rot.
func (d *Device[SPIT, PinT, PWMT]) SetRotation(rot Rotation) error {
	d.cfg.Rotation = rot & 3
	d.updateGeometry()
	return d.writeCmdBytes(cmdMADCTL, d.madctlByte())
}

// SetBacklight sets backlight brightness from 0 (off) to 100 (full brightness).
// Values above 100 are clamped to 100.
func (d *Device[SPIT, PinT, PWMT]) SetBacklight(percent uint8) error {
	if percent > 100 {
		percent = 100
	}
	if d.cfg.HasBLPWM {
		return d.cfg.BLPWM.SetDuty(uint32(percent), 100)
	}
	if d.cfg.HasBL {
		d.setBLPin(percent != 0)
	}
	return nil
}

func (d *Device[SPIT, PinT, PWMT]) setBLPin(on bool) {
	level := on
	if d.cfg.BLActiveLow {
		level = !level
	}
	d.cfg.BL.Set(level)
}

// setWindow programs CASET (0x2A), RASET (0x2B), and issues RAMWR (0x2C) with
// CS kept asserted and DC switched to data mode so pixel bytes can follow.
func (d *Device[SPIT, PinT, PWMT]) beginWindow(x0, y0, x1, y1 uint16) error {
	xs := x0 + d.colStart
	xe := x1 + d.colStart
	ys := y0 + d.rowStart
	ye := y1 + d.rowStart

	d.cmdBuf[0] = byte(xs >> 8)
	d.cmdBuf[1] = byte(xs)
	d.cmdBuf[2] = byte(xe >> 8)
	d.cmdBuf[3] = byte(xe)
	if err := d.writeCmdSlice(cmdCASET, d.cmdBuf[:4]); err != nil {
		return err
	}

	d.cmdBuf[0] = byte(ys >> 8)
	d.cmdBuf[1] = byte(ys)
	d.cmdBuf[2] = byte(ye >> 8)
	d.cmdBuf[3] = byte(ye)
	if err := d.writeCmdSlice(cmdRASET, d.cmdBuf[:4]); err != nil {
		return err
	}

	d.cmdBuf[0] = cmdRAMWR
	d.cfg.DC.Low()
	d.cfg.CS.Low()
	if _, err := d.bus.Write(d.cmdBuf[:1]); err != nil {
		d.cfg.CS.High()
		return err
	}
	d.cfg.DC.High()
	return nil
}

func (d *Device[SPIT, PinT, PWMT]) endWindow() {
	d.cfg.CS.High()
}

// DrawPixel writes a single RGB565 pixel at (x, y). Out-of-bounds coordinates
// are ignored.
func (d *Device[SPIT, PinT, PWMT]) DrawPixel(x, y int, rgb565 uint16) error {
	if x < 0 || y < 0 || x >= d.width || y >= d.height {
		return nil
	}
	if err := d.beginWindow(uint16(x), uint16(y), uint16(x), uint16(y)); err != nil {
		return err
	}
	d.burstBuf[0] = byte(rgb565 >> 8)
	d.burstBuf[1] = byte(rgb565)
	_, err := d.bus.Write(d.burstBuf[:2])
	d.endWindow()
	return err
}

// Fill fills the entire screen with a solid 16-bit RGB565 color.
func (d *Device[SPIT, PinT, PWMT]) Fill(rgb565 uint16) error {
	return d.FillRect(d.Bounds(), rgb565)
}

// FillRect fills r (clipped to display bounds) with a solid 16-bit RGB565 color
// using zero-allocation burst writes.
func (d *Device[SPIT, PinT, PWMT]) FillRect(r display.Rect, rgb565 uint16) error {
	r, ok := d.clipRect(r)
	if !ok {
		return nil
	}
	if err := d.beginWindow(uint16(r.X), uint16(r.Y), uint16(r.X+r.W-1), uint16(r.Y+r.H-1)); err != nil {
		return err
	}

	total := r.W * r.H
	chunkPixels := total
	if chunkPixels > burstPixels {
		chunkPixels = burstPixels
	}
	hi := byte(rgb565 >> 8)
	lo := byte(rgb565)
	for i := 0; i < chunkPixels; i++ {
		d.burstBuf[i*2] = hi
		d.burstBuf[i*2+1] = lo
	}

	rem := total
	for rem > 0 {
		n := rem
		if n > burstPixels {
			n = burstPixels
		}
		if _, err := d.bus.Write(d.burstBuf[:n*2]); err != nil {
			d.endWindow()
			return err
		}
		rem -= n
	}
	d.endWindow()
	return nil
}

// WriteRGB565BE streams pre-packed big-endian RGB565 bytes directly into
// rectangle r without byte-swapping.
func (d *Device[SPIT, PinT, PWMT]) WriteRGB565BE(r display.Rect, bePixels []byte) error {
	if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > d.width || r.Y+r.H > d.height {
		return display.ErrInvalidSurface
	}
	need := r.W * r.H * 2
	if len(bePixels) < need {
		return display.ErrInvalidSurface
	}
	if err := d.beginWindow(uint16(r.X), uint16(r.Y), uint16(r.X+r.W-1), uint16(r.Y+r.H-1)); err != nil {
		return err
	}
	_, err := d.bus.Write(bePixels[:need])
	d.endWindow()
	return err
}

// Flush implements display.FlushDisplay, transferring rectangle r from pixels
// (laid out with stride bytes per row in format) to the ST7735 GRAM.
//
// Supported formats follow pkg.si-go.dev/drivers/core/display memory layout
// conventions on little-endian MCUs:
//   - display.RGB565:   2 bytes/pixel, little-endian uint16 (lo, hi)
//   - display.RGB888:   3 bytes/pixel, little-endian 0x00RRGGBB (B, G, R)
//   - display.XRGB8888: 4 bytes/pixel, little-endian 0xXXRRGGBB (B, G, R, X)
//   - display.ARGB8888: 4 bytes/pixel, little-endian 0xAARRGGBB (B, G, R, A)
func (d *Device[SPIT, PinT, PWMT]) Flush(r display.Rect, pixels []byte, stride int, format display.PixelFormat) error {
	if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > d.width || r.Y+r.H > d.height {
		return display.ErrInvalidSurface
	}
	bpp, err := display.BytesPerPixel(format)
	if err != nil {
		return err
	}
	minStride := r.W * bpp
	if stride == 0 {
		stride = minStride
	}
	if stride < minStride {
		return display.ErrInvalidSurface
	}
	minBytes := (r.H-1)*stride + minStride
	if len(pixels) < minBytes {
		return display.ErrInvalidSurface
	}

	if err := d.beginWindow(uint16(r.X), uint16(r.Y), uint16(r.X+r.W-1), uint16(r.Y+r.H-1)); err != nil {
		return err
	}

	buffered := 0
	for row := 0; row < r.H; row++ {
		srcRow := pixels[row*stride:]
		for col := 0; col < r.W; col++ {
			var hi, lo byte
			switch format {
			case display.RGB565:
				i := col * 2
				lo = srcRow[i]
				hi = srcRow[i+1]
			case display.RGB888:
				i := col * 3
				c := packRGB565(srcRow[i+2], srcRow[i+1], srcRow[i])
				hi = byte(c >> 8)
				lo = byte(c)
			case display.XRGB8888, display.ARGB8888:
				i := col * 4
				c := packRGB565(srcRow[i+2], srcRow[i+1], srcRow[i])
				hi = byte(c >> 8)
				lo = byte(c)
			}
			d.burstBuf[buffered] = hi
			d.burstBuf[buffered+1] = lo
			buffered += 2
			if buffered == len(d.burstBuf) {
				if _, err := d.bus.Write(d.burstBuf[:]); err != nil {
					d.endWindow()
					return err
				}
				buffered = 0
			}
		}
	}
	if buffered > 0 {
		if _, err := d.bus.Write(d.burstBuf[:buffered]); err != nil {
			d.endWindow()
			return err
		}
	}
	d.endWindow()
	return nil
}

func packRGB565(r, g, b byte) uint16 {
	return (uint16(r&0xF8) << 8) | (uint16(g&0xFC) << 3) | (uint16(b) >> 3)
}

func (d *Device[SPIT, PinT, PWMT]) clipRect(r display.Rect) (display.Rect, bool) {
	x0 := r.X
	y0 := r.Y
	x1 := r.X + r.W
	y1 := r.Y + r.H
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > d.width {
		x1 = d.width
	}
	if y1 > d.height {
		y1 = d.height
	}
	if x0 >= x1 || y0 >= y1 {
		return display.Rect{}, false
	}
	return display.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

func (d *Device[SPIT, PinT, PWMT]) writeCmd(cmd byte) error {
	d.cmdBuf[0] = cmd
	d.cfg.DC.Low()
	d.cfg.CS.Low()
	_, err := d.bus.Write(d.cmdBuf[:1])
	d.cfg.CS.High()
	return err
}

func (d *Device[SPIT, PinT, PWMT]) writeCmdBytes(cmd byte, params ...byte) error {
	n := len(params)
	if n > len(d.cmdBuf) {
		return display.ErrInvalidConfig
	}
	copy(d.cmdBuf[:n], params)
	return d.writeCmdSlice(cmd, d.cmdBuf[:n])
}

func (d *Device[SPIT, PinT, PWMT]) writeCmdSlice(cmd byte, params []byte) error {
	var c [1]byte
	c[0] = cmd
	d.cfg.DC.Low()
	d.cfg.CS.Low()
	if _, err := d.bus.Write(c[:]); err != nil {
		d.cfg.CS.High()
		return err
	}
	if len(params) > 0 {
		d.cfg.DC.High()
		if _, err := d.bus.Write(params); err != nil {
			d.cfg.CS.High()
			return err
		}
	}
	d.cfg.CS.High()
	return nil
}
