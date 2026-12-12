package ws2812

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/spi"
	"pkg.si-go.dev/drivers/core/primitives/color"
)

type fakeTransport struct {
	frames [][]byte
	times  []time.Time
	err    error
}

func (f *fakeTransport) Transmit(buf []byte) error {
	f.frames = append(f.frames, append([]byte(nil), buf...))
	f.times = append(f.times, time.Now())
	return f.err
}

func TestOrders(t *testing.T) {
	px := []color.RGBW{{R: 0x11, G: 0x22, B: 0x33}}
	for _, tc := range []struct {
		order Order
		want  []byte
	}{
		{OrderGRB, []byte{0x22, 0x11, 0x33}},
		{OrderRGB, []byte{0x11, 0x22, 0x33}},
		{OrderRBG, []byte{0x11, 0x33, 0x22}},
		{OrderGBR, []byte{0x22, 0x33, 0x11}},
		{OrderBRG, []byte{0x33, 0x11, 0x22}},
		{OrderBGR, []byte{0x33, 0x22, 0x11}},
	} {
		f := &fakeTransport{}
		d, err := New(f, Config{Order: tc.order, Buffer: make([]byte, 3)})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Write(px); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(f.frames[0], tc.want) {
			t.Errorf("order %d: got % x, want % x", tc.order, f.frames[0], tc.want)
		}
	}
}

func TestRGBW(t *testing.T) {
	f := &fakeTransport{}
	d, err := New(f, Config{RGBW: true, Buffer: make([]byte, 8)})
	if err != nil {
		t.Fatal(err)
	}
	if d.Len() != 2 {
		t.Fatalf("Len = %d, want 2", d.Len())
	}
	if err := d.Write([]color.RGBW{{R: 1, G: 2, B: 3, W: 4}, {R: 5, G: 6, B: 7, W: 8}}); err != nil {
		t.Fatal(err)
	}
	if want := []byte{2, 1, 3, 4, 6, 5, 7, 8}; !bytes.Equal(f.frames[0], want) {
		t.Errorf("got % x, want % x", f.frames[0], want)
	}
}

func TestPartialFrame(t *testing.T) {
	f := &fakeTransport{}
	d, _ := New(f, Config{Buffer: make([]byte, 9)})
	if err := d.Write([]color.RGBW{{R: 1, G: 2, B: 3}}); err != nil {
		t.Fatal(err)
	}
	if len(f.frames[0]) != 3 {
		t.Errorf("sent %d bytes, want 3", len(f.frames[0]))
	}
}

func TestBrightness(t *testing.T) {
	f := &fakeTransport{}
	d, _ := New(f, Config{Order: OrderRGB, Buffer: make([]byte, 3)})
	for _, tc := range []struct {
		b    uint8
		want []byte
	}{
		{255, []byte{255, 128, 0}},
		{128, []byte{128, 64, 0}},
		{0, []byte{0, 0, 0}},
	} {
		d.SetBrightness(tc.b)
		d.ready = time.Time{} // skip the latch wait
		if err := d.Write([]color.RGBW{{R: 255, G: 128}}); err != nil {
			t.Fatal(err)
		}
		if got := f.frames[len(f.frames)-1]; !bytes.Equal(got, tc.want) {
			t.Errorf("brightness %d: got %v, want %v", tc.b, got, tc.want)
		}
	}
}

func TestBufferTooSmall(t *testing.T) {
	f := &fakeTransport{}
	d, _ := New(f, Config{Buffer: make([]byte, 5)})
	if err := d.Write(make([]color.RGBW, 2)); err != hal.ErrInvalidBuffer {
		t.Fatalf("err = %v, want ErrInvalidBuffer", err)
	}
	if len(f.frames) != 0 {
		t.Error("transmitted a frame that did not fit")
	}
}

func TestInvalidConfig(t *testing.T) {
	if _, err := New(&fakeTransport{}, Config{Order: OrderBGR + 1}); err != hal.ErrInvalidConfig {
		t.Errorf("bad order: err = %v", err)
	}
	if _, err := New(&fakeTransport{}, Config{ResetTime: -1}); err != hal.ErrInvalidConfig {
		t.Errorf("negative reset: err = %v", err)
	}
}

func TestLatchGap(t *testing.T) {
	const reset = 5 * time.Millisecond
	f := &fakeTransport{}
	d, _ := New(f, Config{ResetTime: reset, Buffer: make([]byte, 3)})
	for i := 0; i < 3; i++ {
		if err := d.Write([]color.RGBW{{}}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i < len(f.times); i++ {
		if gap := f.times[i].Sub(f.times[i-1]); gap < reset {
			t.Errorf("frame %d sent %v after the previous one, want >= %v", i, gap, reset)
		}
	}
}

func TestTransportError(t *testing.T) {
	want := errors.New("boom")
	d, _ := New(&fakeTransport{err: want}, Config{Buffer: make([]byte, 3)})
	if err := d.Write([]color.RGBW{{}}); err != want {
		t.Errorf("err = %v, want %v", err, want)
	}
}

type fakeSPI struct {
	mode    spi.Mode
	setMode bool
	hz      uint32 // the controller's best rate at or below the request
	written []byte
}

func (f *fakeSPI) Transfer(tx, rx []byte) error { return nil }
func (f *fakeSPI) Read(p []byte) (int, error)   { return len(p), nil }
func (f *fakeSPI) Write(p []byte) (int, error) {
	f.written = append(f.written, p...)
	return len(p), nil
}
func (f *fakeSPI) SetMode(m spi.Mode) error { f.mode, f.setMode = m, true; return nil }
func (f *fakeSPI) SetFrequency(hz uint32) (uint32, error) {
	if f.hz < hz {
		return f.hz, nil
	}
	return hz, nil
}

// expand is the reference encoding: each bit becomes 100 or 110.
func expand(buf []byte) []byte {
	var out []byte
	var acc uint32
	nbits := 0
	for _, b := range buf {
		for bit := 7; bit >= 0; bit-- {
			code := uint32(0b100)
			if b&(1<<bit) != 0 {
				code = 0b110
			}
			acc = acc<<3 | code
			nbits += 3
			for nbits >= 8 {
				out = append(out, byte(acc>>(nbits-8)))
				nbits -= 8
			}
		}
	}
	return out
}

func TestSPIEncoding(t *testing.T) {
	bus := &fakeSPI{hz: 48_000_000}
	tr, err := NewSPI(bus, make([]byte, 3*4))
	if err != nil {
		t.Fatal(err)
	}
	if bus.mode != 0 || bus.setMode {
		t.Errorf("NewSPI changed the mode to %d", bus.mode)
	}
	in := []byte{0x00, 0xFF, 0xA5, 0x3C}
	if err := tr.Transmit(in); err != nil {
		t.Fatal(err)
	}
	if want := expand(in); !bytes.Equal(bus.written, want) {
		t.Errorf("got % x, want % x", bus.written, want)
	}
	// 0x00 is 100 100 100 100 100 100 100 100.
	if want := []byte{0x92, 0x49, 0x24}; !bytes.Equal(bus.written[:3], want) {
		t.Errorf("0x00 encoded as % x, want % x", bus.written[:3], want)
	}
}

func TestSPIScratchTooSmall(t *testing.T) {
	tr, _ := NewSPI(&fakeSPI{hz: SPIFrequency}, make([]byte, 5))
	if err := tr.Transmit([]byte{1, 2}); err != hal.ErrInvalidBuffer {
		t.Errorf("err = %v, want ErrInvalidBuffer", err)
	}
}

func TestSPIFrequencyOutOfRange(t *testing.T) {
	if _, err := NewSPI(&fakeSPI{hz: 1_000_000}, nil); err != hal.ErrInvalidConfig {
		t.Errorf("err = %v, want ErrInvalidConfig", err)
	}
}

func TestDeviceOverSPI(t *testing.T) {
	bus := &fakeSPI{hz: SPIFrequency}
	tr, _ := NewSPI(bus, make([]byte, 9))
	d, _ := New(tr, Config{Buffer: make([]byte, 3)})
	if err := d.Write([]color.RGBW{{R: 0xFF, B: 0x0F}}); err != nil {
		t.Fatal(err)
	}
	if want := expand([]byte{0x00, 0xFF, 0x0F}); !bytes.Equal(bus.written, want) {
		t.Errorf("got % x, want % x", bus.written, want)
	}
}
