package display

import (
	"time"

	"pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7/hal/dsihost"
	"pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7/hal/ltdc"
	"pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7/hal/pin"
	dsihostreg "pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7/reg/dsihost"
	"pkg.si-go.dev/drivers/core/display"
)

const (
	Width  = 480
	Height = 800
)

type GigaDisplay struct {
	LTDC ltdc.LTDC
	DSI  dsihost.DSIHost

	ResetPin     pin.Pin
	TEPin        pin.Pin
	BacklightPin pin.Pin

	fillColor uint32
	surface   display.Surface
	config    PipelineConfig

	// clutEnabled records that layer 1's CLUT is on: configured with one, or
	// turned on by SetPalette or PresentWithPalette.
	clutEnabled bool
}

type Config struct {
	PipelineConfig PipelineConfig
	Surface        display.Surface

	// FillColor is what Init clears the surface to: a color in the surface's
	// format, or a palette index for an L8 surface.
	FillColor uint32

	ResetPin     pin.Pin
	TEPin        pin.Pin
	BacklightPin pin.Pin
}

var instance GigaDisplay

// Display is the single Arduino Giga Display Shield instance.
var Display = &instance

func (g *GigaDisplay) Configure(config Config) {
	*g = GigaDisplay{
		LTDC:         ltdc.LTDC{},
		DSI:          dsihost.DSIHOST,
		ResetPin:     config.ResetPin,
		TEPin:        config.TEPin,
		BacklightPin: config.BacklightPin,

		fillColor: config.FillColor,
		surface:   config.Surface,
		config:    config.PipelineConfig,

		// Init's LTDC configuration turns the CLUT on if the layer has one.
		clutEnabled: config.PipelineConfig.LTDC.Layers[0].CLUT != nil,
	}
}

func New(config Config) *GigaDisplay {
	instance.Configure(config)
	return &instance
}

func (g *GigaDisplay) Bounds() display.Rect {
	return display.Rect{X: 0, Y: 0, W: Width, H: Height}
}

func (g *GigaDisplay) Surface() display.Surface {
	return g.surface
}

func (g *GigaDisplay) SetSurface(surface display.Surface) error {
	if err := validateSurface(surface); err != nil {
		return err
	}

	g.surface = surface
	return g.LTDC.SetLayerFramebuffer(ltdc.Layer1, surface.Ptr, true)
}

func (g *GigaDisplay) Present(surface display.Surface) error {
	if err := validateSurface(surface); err != nil {
		return err
	}

	if err := g.LTDC.SetLayerFramebufferAndWait(
		ltdc.Layer1,
		surface.Ptr,
	); err != nil {
		return err
	}

	// Do not update this until the vertical-blank reload has actually happened.
	g.surface = surface
	return nil
}

// paletteTimeout bounds the wait for a vertical blanking period: two frames
// at the panel's ~51 Hz refresh.
const paletteTimeout = 40 * time.Millisecond

// SetPalette replaces the palette an L8 surface scans out through. It waits
// for the next vertical blanking period and loads the LTDC CLUT there, so the
// change never tears; call it after Init. Entries are 0x00RRGGBB. To start
// with a palette instead of a blank screen, set the layer's CLUT in the
// PipelineConfig (PipelineConfig.LTDC.Layers[0].CLUT) before Init.
func (g *GigaDisplay) SetPalette(palette *ltdc.CLUT) error {
	if g.surface.Format != display.L8 {
		return display.ErrInvalidPixelFormat
	}
	if err := g.LTDC.LoadCLUTInVerticalBlank(ltdc.Layer1, palette, paletteTimeout); err != nil {
		return err
	}
	// A pipeline configured without a CLUT starts with it disabled.
	if err := g.LTDC.EnableCLUT(ltdc.Layer1, true, true); err != nil {
		return err
	}
	g.clutEnabled = true
	return nil
}

// PresentWithPalette scans out surface, an L8 surface, through palette from
// the same frame on, without waiting for a second vertical blank. It
// schedules the framebuffer switch for the next vertical blanking period,
// waits for it without sleeping, and loads the CLUT straight away, well
// inside the blanking period (about 1.7 ms here). A nil palette makes it
// Present.
func (g *GigaDisplay) PresentWithPalette(surface display.Surface, palette *ltdc.CLUT) error {
	if palette == nil {
		return g.Present(surface)
	}
	if err := validateSurface(surface); err != nil {
		return err
	}
	if surface.Format != display.L8 {
		return display.ErrInvalidPixelFormat
	}

	// Schedule the switch, then spin until the vertical-blank reload has
	// happened: WaitVerticalBlank re-arms the same reload and returns as soon
	// as the LTDC clears it.
	if err := g.LTDC.SetLayerFramebuffer(ltdc.Layer1, surface.Ptr, true); err != nil {
		return err
	}
	if err := g.LTDC.WaitVerticalBlank(paletteTimeout); err != nil {
		return err
	}
	g.surface = surface

	if err := g.LTDC.LoadCLUT(ltdc.Layer1, palette); err != nil {
		return err
	}
	if !g.clutEnabled {
		// Still in the blanking period, so an immediate reload doesn't tear.
		if err := g.LTDC.EnableCLUT(ltdc.Layer1, true, false); err != nil {
			return err
		}
		g.clutEnabled = true
	}
	return nil
}

// WaitVBlank waits for the start of the panel's next vertical blanking
// period.
func (g *GigaDisplay) WaitVBlank() error {
	return g.LTDC.WaitVerticalBlank(paletteTimeout)
}

// Init mirrors Arduino's dsi_init followed by st7701_init.
//
// The important ordering detail is that LTDC global timing is enabled before
// the DSI host starts, while the LTDC layer registers are configured after
// HAL_DSI_Refresh/WCR.LTDCEN. Arduino does the same: HAL_LTDC_Init,
// HAL_DSI_Start, HAL_DSI_Refresh, then dsi_layerInit/drawCurrentFrameBuffer.
func (g *GigaDisplay) Init() error {
	if err := validateSurface(g.surface); err != nil {
		return err
	}

	// Turn off the backlight during initialization.
	_ = g.SetBacklight(0x00)

	// Fill the buffer with white pixels.
	switch g.surface.Format {
	case display.L8:
		fillL8(g.surface, uint8(g.fillColor))
	case display.RGB565:
		fillRGB565(g.surface, uint16(g.fillColor))
	case display.RGB888:
		fillRGB888(g.surface, g.fillColor)
	default:
		return display.ErrInvalidPixelFormat
	}

	// Hardware reset before the DSI link starts talking to the panel.
	if err := g.Reset(); err != nil {
		_ = g.HardStop()
		return err
	}

	if err := g.configureDSIHost(); err != nil {
		_ = g.HardStop()
		return err
	}

	if err := g.configureLTDC(); err != nil {
		_ = g.HardStop()
		return err
	}

	if err := g.DSI.Start(); err != nil {
		_ = g.HardStop()
		return err
	}

	if err := g.initST7701(); err != nil {
		_ = g.HardStop()
		return err
	}

	g.DSI.EnableLTDC()

	return g.SetBacklight(0xFF)
}

func keepFirstErr(first, err error) error {
	if first != nil {
		return first
	}
	return err
}

func (g *GigaDisplay) DeInit() error {
	var firstErr error

	firstErr = keepFirstErr(firstErr, g.SetBacklight(0))
	firstErr = keepFirstErr(firstErr, g.DisplayOff())
	time.Sleep(20 * time.Millisecond)
	firstErr = keepFirstErr(firstErr, g.SleepIn())

	g.DSI.Stop()
	g.LTDC.Disable()

	if g.ResetPin != pin.NoPin {
		g.ResetPin.Low()
	}

	return firstErr
}

func (g *GigaDisplay) HardStop() error {
	_ = g.SetBacklight(0)

	g.DSI.Stop()
	g.LTDC.Disable()

	if g.ResetPin != pin.NoPin {
		g.ResetPin.Low()
	}
	return nil
}

func (g *GigaDisplay) Reset() error {
	if g.ResetPin == pin.NoPin {
		return nil
	}

	g.ResetPin.SetOutputMode(pin.PushPull)
	g.ResetPin.SetPullMode(pin.PullNone)
	g.ResetPin.SetSpeedMode(pin.LowSpeed)
	g.ResetPin.SetMode(pin.Output)

	g.ResetPin.Low()
	time.Sleep(10 * time.Millisecond)

	g.ResetPin.High()
	time.Sleep(120 * time.Millisecond)
	return nil
}

func (g *GigaDisplay) SleepOut() error {
	if err := g.dcsShortNP(0x11); err != nil {
		return err
	}
	time.Sleep(120 * time.Millisecond)
	return nil
}

func (g *GigaDisplay) SleepIn() error {
	return g.dcsShortNP(0x10)
}

func (g *GigaDisplay) DisplayOn() error {
	return g.dcsShortNP(0x29)
}

func (g *GigaDisplay) DisplayOff() error {
	return g.dcsShortNP(0x28)
}

func (g *GigaDisplay) SetBacklight(percent uint8) error {
	if g.BacklightPin == pin.NoPin {
		return nil
	}

	g.BacklightPin.SetOutputMode(pin.PushPull)
	g.BacklightPin.SetPullMode(pin.PullNone)
	g.BacklightPin.SetSpeedMode(pin.LowSpeed)
	g.BacklightPin.SetMode(pin.Output)

	g.BacklightPin.Set(percent != 0)
	return nil
}

func (g *GigaDisplay) configureLTDC() error {
	return g.LTDC.Configure(g.config.LTDC)
}

func (g *GigaDisplay) configureDSIHost() error {
	cfg := g.config.DSI
	cfg.Enable = true
	cfg.LPCommandMode = true
	return g.DSI.Configure(cfg)
}

func validateSurface(s display.Surface) error {
	if s.Ptr == nil {
		return display.ErrInvalidSurface
	}
	if s.Width != Width || s.Height != Height {
		return display.ErrInvalidSurface
	}

	bpp, err := bytesPerPixel(s.Format)
	if err != nil {
		return err
	}

	minStride := Width * bpp
	minLen := minStride * Height

	if s.Stride < minStride {
		return display.ErrInvalidSurface
	}
	if s.Len < uintptr(minLen) {
		return display.ErrInvalidSurface
	}
	return nil
}

// dcsLong wraps DSI.DCSLongWrite with diagnostic dumps and a brief inter-command delay.
func (g *GigaDisplay) dcsLong(packet []byte) error {
	if len(packet) == 0 {
		return nil
	}

	for dsihostreg.Dsihost.Dsigpsr.GetCmdff() {
	}

	err := g.DSI.DCSLongWrite(0, packet[0], packet[1:])
	if err != nil {
		return err
	}

	return nil
}

func (g *GigaDisplay) genericLongWrite(packet []byte) error {
	if len(packet) == 0 {
		return nil
	}

	const maxParams = 19
	if len(packet)-1 > maxParams {
		return display.ErrInvalidConfig
	}

	for dsihostreg.Dsihost.Dsigpsr.GetCmdff() {
	}

	err := g.DSI.DCSLongWrite(0, packet[0], packet[1:])
	if err != nil {
		return err
	}

	return nil
}

// genShort1P sends DT=0x13 with two data bytes.
func (g *GigaDisplay) genShort1P(cmd byte, param byte) error {
	for dsihostreg.Dsihost.Dsigpsr.GetCmdff() {
	}

	err := g.DSI.GenericShortWrite1P(0, cmd, param)
	if err != nil {
		return err
	}
	return nil
}

func (g *GigaDisplay) dcsShortNP(cmd byte) error {
	for dsihostreg.Dsihost.Dsigpsr.GetCmdff() {
	}

	if err := g.DSI.DCSShortWrite(0, cmd); err != nil {
		return err
	}
	return nil
}

func (g *GigaDisplay) dcsRead(cmd byte) (byte, error) {
	var buf [1]byte
	n, err := g.DSI.DCSRead(0, cmd, buf[:])
	if err != nil {
		return 0, err
	}
	if n < 1 {
		return 0, display.ErrInvalidConfig
	}
	return buf[0], nil
}

func bytesPerPixel(format display.PixelFormat) (int, error) {
	switch format {
	case display.L8:
		return 1, nil
	case display.RGB565:
		return 2, nil
	case display.RGB888:
		return 3, nil
	default:
		return 0, display.ErrInvalidSurface
	}
}

func ltdcPixelFormat(format display.PixelFormat) (ltdc.PixelFormat, error) {
	switch format {
	case display.L8:
		return ltdc.PixelFormatL8, nil
	case display.RGB565:
		return ltdc.PixelFormatRGB565, nil
	case display.RGB888:
		return ltdc.PixelFormatRGB888, nil
	default:
		return 0, display.ErrInvalidSurface
	}
}
