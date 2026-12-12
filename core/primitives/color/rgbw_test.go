package color

import "testing"

func TestRGBWConversions(t *testing.T) {
	c := RGBA(200, 150, 100, 7)
	if got, want := c.RGBW(), (RGBW{200, 150, 100, 0}); got != want {
		t.Errorf("RGBW() = %v, want %v", got, want)
	}
	if got, want := c.RGBWExtractWhite(), (RGBW{100, 50, 0, 100}); got != want {
		t.Errorf("RGBWExtractWhite() = %v, want %v", got, want)
	}
	if got, want := White.RGBWExtractWhite(), (RGBW{0, 0, 0, 255}); got != want {
		t.Errorf("White.RGBWExtractWhite() = %v, want %v", got, want)
	}
	// Folding white back in inverts extraction (with alpha made opaque).
	if got, want := c.RGBWExtractWhite().Color(), c.WithAlpha(0xFF); got != want {
		t.Errorf("round trip = %v, want %v", got, want)
	}
	if got, want := (RGBW{200, 10, 0, 100}).Color(), (Color{255, 110, 100, 255}); got != want {
		t.Errorf("saturating Color() = %v, want %v", got, want)
	}
}

func TestRGBWPacking(t *testing.T) {
	c := RGBW{0x12, 0x34, 0x56, 0x78}
	if got := c.RGBW32(); got != 0x12345678 {
		t.Errorf("RGBW32() = %#x", got)
	}
	if got := FromRGBW32(0x12345678); got != c {
		t.Errorf("FromRGBW32() = %v, want %v", got, c)
	}
}

func TestRGBWScale(t *testing.T) {
	c := RGBW{255, 128, 1, 0}
	for _, tc := range []struct {
		b    uint8
		want RGBW
	}{
		{255, c},
		{128, RGBW{128, 64, 0, 0}},
		{0, RGBW{}},
	} {
		if got := c.Scale8(tc.b); got != tc.want {
			t.Errorf("Scale8(%d) = %v, want %v", tc.b, got, tc.want)
		}
	}
	if got, want := (RGBW{100, 200, 0, 50}).Scale(2), (RGBW{200, 255, 0, 100}); got != want {
		t.Errorf("Scale(2) = %v, want %v", got, want)
	}
}

func TestRGBWLerp(t *testing.T) {
	a, b := RGBW{0, 0, 0, 0}, RGBW{100, 200, 50, 255}
	if got, want := a.Lerp(b, 0.5), (RGBW{50, 100, 25, 128}); got != want {
		t.Errorf("Lerp(0.5) = %v, want %v", got, want)
	}
	if got := a.Lerp(b, 2); got != b {
		t.Errorf("Lerp(2) = %v, want %v", got, b)
	}
}
