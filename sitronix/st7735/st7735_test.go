package st7735

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/pin"
	"pkg.si-go.dev/chip/core/hal/pwm"
	"pkg.si-go.dev/chip/core/hal/spi"
	"pkg.si-go.dev/drivers/core/display"
)

type spiRecord struct {
	dc   bool
	data []byte
}

type mockPinState struct {
	level bool
	mode  pin.Mode
}

type mockPin struct {
	state *mockPinState
}

func newMockPin() mockPin { return mockPin{state: &mockPinState{}} }

func (p mockPin) High()                                                   { p.state.level = true }
func (p mockPin) Low()                                                    { p.state.level = false }
func (p mockPin) Toggle()                                                 { p.state.level = !p.state.level }
func (p mockPin) Set(on bool)                                             { p.state.level = on }
func (p mockPin) Get() bool                                               { return p.state.level }
func (p mockPin) SetMode(m pin.Mode)                                      { p.state.mode = m }
func (p mockPin) GetMode() pin.Mode                                       { return p.state.mode }
func (p mockPin) SetOutputMode(pin.OutputMode)                            {}
func (p mockPin) GetOutputMode() pin.OutputMode                           { return 0 }
func (p mockPin) SetSpeedMode(pin.SpeedMode)                              {}
func (p mockPin) GetSpeedMode() pin.SpeedMode                             { return 0 }
func (p mockPin) SetPullMode(pin.PullMode)                                {}
func (p mockPin) GetPullMode() pin.PullMode                               { return 0 }
func (p mockPin) SetInterrupt(pin.IRQMode, pin.InterruptHandler[mockPin]) {}
func (p mockPin) ClearInterrupt()                                         {}

type mockSPI struct {
	dcPin   mockPin
	csPin   mockPin
	records []spiRecord
}

func (s *mockSPI) Write(p []byte) (int, error) {
	if s.csPin.Get() {
		panic("SPI write while CS is high")
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	s.records = append(s.records, spiRecord{
		dc:   s.dcPin.Get(),
		data: cp,
	})
	return len(p), nil
}

func (s *mockSPI) Read(p []byte) (int, error)             { clear(p); return len(p), nil }
func (s *mockSPI) Transfer(tx, rx []byte) error           { _, _ = s.Write(tx); clear(rx); return nil }
func (s *mockSPI) SetMode(spi.Mode) error                 { return nil }
func (s *mockSPI) SetFrequency(hz uint32) (uint32, error) { return hz, nil }

type mockPWM struct {
	enabled bool
	max     uint32
	duty    uint32
}

func (m *mockPWM) Enable(en bool)                    { m.enabled = en }
func (m *mockPWM) Enabled() bool                     { return m.enabled }
func (m *mockPWM) Max() uint32                       { return m.max }
func (m *mockPWM) Set(v uint32)                      { m.duty = v }
func (m *mockPWM) Duty() uint32                      { return m.duty }
func (m *mockPWM) Frequency() uint32                 { return 50_000 }
func (m *mockPWM) Period() time.Duration             { return 20 * time.Microsecond }
func (m *mockPWM) SetPulseWidth(time.Duration) error { return nil }
func (m *mockPWM) SetDuty(num, denom uint32) error {
	ticks, _ := pwm.ScaleDuty(num, denom, m.max)
	m.duty = ticks
	return nil
}

func TestRotationAndWindowOffsets096IPS(t *testing.T) {
	cs := newMockPin()
	dc := newMockPin()
	rst := newMockPin()
	bl := newMockPin()
	bus := &mockSPI{dcPin: dc, csPin: cs}

	dev := New(bus, Config[mockPin, NoPWM]{
		CS:       cs,
		DC:       dc,
		RST:      rst,
		HasRST:   true,
		BL:       bl,
		HasBL:    true,
		Geometry: Preset096IPS80x160,
		Rotation: Rotation90,
	})

	if dev.Width() != 160 || dev.Height() != 80 {
		t.Fatalf("expected 160x80 at Rotation90, got %dx%d", dev.Width(), dev.Height())
	}

	// Draw one pixel at (0, 0) in Rotation90: CASET should add RowOffset=1, RASET should add ColOffset=26.
	bus.records = nil
	if err := dev.DrawPixel(0, 0, 0xF800); err != nil {
		t.Fatalf("DrawPixel failed: %v", err)
	}
	if len(bus.records) != 6 {
		t.Fatalf("expected 6 SPI writes (CASET+data, RASET+data, RAMWR+pixel), got %d", len(bus.records))
	}
	if !bytes.Equal(bus.records[0].data, []byte{cmdCASET}) || bus.records[0].dc {
		t.Fatalf("unexpected CASET cmd: %+v", bus.records[0])
	}
	if !bytes.Equal(bus.records[1].data, []byte{0x00, 1, 0x00, 1}) || !bus.records[1].dc {
		t.Fatalf("expected CASET [1..1], got %v", bus.records[1].data)
	}
	if !bytes.Equal(bus.records[2].data, []byte{cmdRASET}) || bus.records[2].dc {
		t.Fatalf("unexpected RASET cmd: %+v", bus.records[2])
	}
	if !bytes.Equal(bus.records[3].data, []byte{0x00, 26, 0x00, 26}) || !bus.records[3].dc {
		t.Fatalf("expected RASET [26..26], got %v", bus.records[3].data)
	}
	if !bytes.Equal(bus.records[5].data, []byte{0xF8, 0x00}) || !bus.records[5].dc {
		t.Fatalf("expected big-endian RGB565 [0xF8, 0x00], got %v", bus.records[5].data)
	}

	// Switch to portrait Rotation0: 80x160, CASET adds ColOffset=26, RASET adds RowOffset=1.
	if err := dev.SetRotation(Rotation0); err != nil {
		t.Fatalf("SetRotation failed: %v", err)
	}
	if dev.Width() != 80 || dev.Height() != 160 {
		t.Fatalf("expected 80x160 at Rotation0, got %dx%d", dev.Width(), dev.Height())
	}
	bus.records = nil
	if err := dev.DrawPixel(2, 3, 0x07E0); err != nil {
		t.Fatalf("DrawPixel portrait failed: %v", err)
	}
	if !bytes.Equal(bus.records[1].data, []byte{0x00, 28, 0x00, 28}) {
		t.Fatalf("expected portrait CASET [28..28], got %v", bus.records[1].data)
	}
	if !bytes.Equal(bus.records[3].data, []byte{0x00, 4, 0x00, 4}) {
		t.Fatalf("expected portrait RASET [4..4], got %v", bus.records[3].data)
	}
}

func TestFlushFormatsAndPWMBacklight(t *testing.T) {
	cs := newMockPin()
	dc := newMockPin()
	bus := &mockSPI{dcPin: dc, csPin: cs}
	pwmCh := &mockPWM{enabled: true, max: 1000}

	dev := NewWithPWM(bus, Config[mockPin, *mockPWM]{
		CS:       cs,
		DC:       dc,
		BLPWM:    pwmCh,
		HasBLPWM: true,
		Geometry: Preset096IPS80x160,
		Rotation: Rotation90,
	})

	if err := dev.SetBacklight(75); err != nil {
		t.Fatalf("SetBacklight failed: %v", err)
	}
	if pwmCh.duty != 750 {
		t.Fatalf("expected PWM duty 750/1000, got %d", pwmCh.duty)
	}

	// Flush 2x1 little-endian RGB565 pixels: 0xF800 (Red) and 0x001F (Blue).
	le565 := []byte{0x00, 0xF8, 0x1F, 0x00}
	bus.records = nil
	if err := dev.Flush(display.Rect{X: 0, Y: 0, W: 2, H: 1}, le565, 4, display.RGB565); err != nil {
		t.Fatalf("Flush RGB565 failed: %v", err)
	}
	gotPixelData := bus.records[len(bus.records)-1].data
	wantPixelData := []byte{0xF8, 0x00, 0x00, 0x1F}
	if !bytes.Equal(gotPixelData, wantPixelData) {
		t.Fatalf("Flush RGB565 wire bytes = %x, want %x", gotPixelData, wantPixelData)
	}

	// Flush 1x1 ARGB8888 pure green (B=0, G=0xFF, R=0, A=0xFF) -> RGB565 0x07E0.
	argb := []byte{0x00, 0xFF, 0x00, 0xFF}
	bus.records = nil
	if err := dev.Flush(display.Rect{X: 10, Y: 5, W: 1, H: 1}, argb, 4, display.ARGB8888); err != nil {
		t.Fatalf("Flush ARGB8888 failed: %v", err)
	}
	gotGreen := bus.records[len(bus.records)-1].data
	if !bytes.Equal(gotGreen, []byte{0x07, 0xE0}) {
		t.Fatalf("Flush ARGB8888 green = %x, want 07e0", gotGreen)
	}
}
