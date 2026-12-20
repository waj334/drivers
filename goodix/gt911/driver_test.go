package gt911

import (
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/pin"
)

// fakeBus models the GT911's register file.
type fakeBus struct {
	regs [0x200]byte // 0x8000..0x81FF
}

func (b *fakeBus) Tx(addr uint16, w, r []byte) error {
	reg := int(uint16(w[0])<<8|uint16(w[1])) - 0x8000
	copy(b.regs[reg:], w[2:])
	copy(r, b.regs[reg:])
	return nil
}
func (b *fakeBus) SetFrequency(hz uint32) error { return nil }
func (b *fakeBus) Frequency() uint32            { return 400_000 }

func (b *fakeBus) reg(addr int) byte { return b.regs[addr-0x8000] }

// newFakeBus returns a bus whose config has Module_Switch1 = 0x05 (falling
// edge, as the GIGA Display Shield ships) and a valid checksum.
func newFakeBus() *fakeBus {
	b := &fakeBus{}
	cfg := b.regs[regConfigStart-0x8000:]
	cfg[0] = 0x41 // config version
	cfg[configModuleSwitch1Offset] = 0x05
	cfg[configPayloadLength] = ConfigChecksum(cfg[:configPayloadLength])
	return b
}

// fakePin records the interrupt mode it was given.
type fakePin struct {
	irqMode *pin.IRQMode
}

func (fakePin) High()                          {}
func (fakePin) Low()                           {}
func (fakePin) Toggle()                        {}
func (fakePin) Set(on bool)                    {}
func (fakePin) Get() bool                      { return true }
func (fakePin) SetMode(mode pin.Mode)          {}
func (fakePin) GetMode() pin.Mode              { return 0 }
func (fakePin) SetOutputMode(o pin.OutputMode) {}
func (fakePin) GetOutputMode() pin.OutputMode  { return 0 }
func (fakePin) SetSpeedMode(s pin.SpeedMode)   {}
func (fakePin) GetSpeedMode() pin.SpeedMode    { return 0 }
func (fakePin) SetPullMode(m pin.PullMode)     {}
func (fakePin) GetPullMode() pin.PullMode      { return 0 }
func (fakePin) ClearInterrupt()                {}
func (p fakePin) SetInterrupt(mode pin.IRQMode, fn pin.InterruptHandler[fakePin]) {
	if p.irqMode != nil && fn != nil {
		*p.irqMode = mode
	}
}

func initDriver(t *testing.T, mode pin.IRQMode, timeout time.Duration, onTouch TouchHandler) (*GT911[*fakeBus, fakePin], *fakeBus, pin.IRQMode) {
	t.Helper()
	bus := newFakeBus()
	var armed pin.IRQMode
	g, err := NewGT911(Config[*fakeBus, fakePin]{
		I2C: bus, IRQ: fakePin{&armed}, Reset: fakePin{},
		IRQMode: mode, ReleaseTimeout: timeout, OnTouch: onTouch,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Init(); err != nil {
		t.Fatal(err)
	}
	return g, bus, armed
}

func TestInitWritesTriggerForIRQMode(t *testing.T) {
	for _, tc := range []struct {
		mode pin.IRQMode
		want byte
	}{
		{pin.NoEdge, 0x04}, // the default, rising edge
		{pin.RisingEdge, 0x04},
		{pin.FallingEdge, 0x05},
		{pin.LowLevel, 0x06},
		{pin.HighLevel, 0x07},
	} {
		_, bus, armed := initDriver(t, tc.mode, 0, nil)
		if got := bus.reg(regModuleSwitch1); got != tc.want {
			t.Errorf("mode %d: Module_Switch1 = %#x, want %#x", tc.mode, got, tc.want)
		}
		cfg := bus.regs[regConfigStart-0x8000:]
		if ConfigChecksum(cfg[:configPayloadLength]) != cfg[configPayloadLength] {
			t.Errorf("mode %d: config checksum not updated", tc.mode)
		}
		if bus.reg(regConfigFresh) != 1 {
			t.Errorf("mode %d: Config_Fresh not set", tc.mode)
		}
		wantArmed := tc.mode
		if wantArmed == pin.NoEdge {
			wantArmed = pin.RisingEdge
		}
		if armed != wantArmed {
			t.Errorf("mode %d: pin armed for %d", tc.mode, armed)
		}
	}
}

func TestBothEdgesRejected(t *testing.T) {
	_, err := NewGT911(Config[*fakeBus, fakePin]{I2C: newFakeBus(), IRQMode: pin.BothEdges})
	if err != ErrIRQMode {
		t.Fatalf("err = %v, want ErrIRQMode", err)
	}
}

// report puts a one-point report in the status and touch registers.
func report(bus *fakeBus, x, y uint16) {
	d := bus.regs[regTouchDataStart-0x8000:]
	d[0], d[1], d[2], d[3], d[4] = 0, byte(x), byte(x>>8), byte(y), byte(y>>8)
	bus.regs[regCoordinateStatus-0x8000] = coordinateStatusReady | 1
}

func TestReleaseTimeout(t *testing.T) {
	var calls []int
	onTouch := func(p []TouchPoint) { calls = append(calls, len(p)) }
	g, bus, _ := initDriver(t, pin.FallingEdge, 30*time.Millisecond, onTouch)

	report(bus, 100, 200)
	if _, pts, _ := g.Poll(); len(pts) != 1 || pts[0].X != 100 || !g.Touching() {
		t.Fatalf("first poll: points %v, touching %v", pts, g.Touching())
	}
	// No new report (the release was missed): still down before the timeout.
	if _, pts, _ := g.Poll(); len(pts) != 1 || !g.Touching() {
		t.Fatalf("poll before timeout: points %v", pts)
	}
	time.Sleep(40 * time.Millisecond)
	if _, pts, _ := g.Poll(); len(pts) != 0 || g.Touching() {
		t.Fatalf("poll after timeout: points %v, touching %v", pts, g.Touching())
	}
	if len(calls) != 2 || calls[0] != 1 || calls[1] != 0 {
		t.Fatalf("OnTouch calls = %v, want [1 0]", calls)
	}
	// Nothing more to report.
	g.Poll()
	if len(calls) != 2 {
		t.Fatalf("extra OnTouch calls: %v", calls)
	}
}

func TestReleaseReport(t *testing.T) {
	var calls []int
	g, bus, _ := initDriver(t, pin.FallingEdge, 0, func(p []TouchPoint) { calls = append(calls, len(p)) })
	report(bus, 1, 2)
	g.Poll()
	bus.regs[regCoordinateStatus-0x8000] = coordinateStatusReady // release: ready, 0 points
	g.Poll()
	if g.Touching() || len(calls) != 2 || calls[1] != 0 {
		t.Fatalf("touching %v, calls %v", g.Touching(), calls)
	}
}

func TestNoTimeoutKeepsTouch(t *testing.T) {
	g, bus, _ := initDriver(t, pin.FallingEdge, 0, nil)
	report(bus, 1, 2)
	g.Poll()
	time.Sleep(20 * time.Millisecond)
	if _, pts, _ := g.Poll(); len(pts) != 1 {
		t.Fatalf("without ReleaseTimeout the touch should stay down, got %v", pts)
	}
}
