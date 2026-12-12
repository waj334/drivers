package color

// RGBW is an 8-bit-per-channel color for emitters with a separate white
// channel, such as SK6812 RGBW LEDs. It has no alpha: every channel is a
// drive level. Like Color it is a 4-byte value type, and its operations never
// allocate, so they are safe in any sigo context including ISRs.
type RGBW struct {
	R uint8
	G uint8
	B uint8
	W uint8
}

// ---------------------------------------------------------------------------
// Conversions
// ---------------------------------------------------------------------------

// RGBW converts c with the white channel off. Alpha is dropped.
func (c Color) RGBW() RGBW { return RGBW{c.R, c.G, c.B, 0} }

// RGBWExtractWhite converts c, moving the part common to R, G and B to the
// white channel: W = min(R, G, B), subtracted from each. Alpha is dropped.
// On RGBW LEDs this renders whites and pastels with the white emitter, which
// is brighter and better balanced than mixing the colored ones.
func (c Color) RGBWExtractWhite() RGBW {
	w := min(c.R, c.G, c.B)
	return RGBW{c.R - w, c.G - w, c.B - w, w}
}

// Color folds the white channel back into R, G and B (saturating) and
// returns an opaque Color. It inverts RGBWExtractWhite.
func (c RGBW) Color() Color {
	return Color{addSat8(c.R, c.W), addSat8(c.G, c.W), addSat8(c.B, c.W), 0xFF}
}

func addSat8(a, b uint8) uint8 {
	if s := uint16(a) + uint16(b); s < 0xFF {
		return uint8(s)
	}
	return 0xFF
}

// FromRGBW32 unpacks a 0xRRGGBBWW word.
func FromRGBW32(v uint32) RGBW {
	return RGBW{uint8(v >> 24), uint8(v >> 16), uint8(v >> 8), uint8(v)}
}

// RGBW32 packs to 0xRRGGBBWW.
func (c RGBW) RGBW32() uint32 {
	return uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | uint32(c.W)
}

// ---------------------------------------------------------------------------
// Operations
// ---------------------------------------------------------------------------

// Scale multiplies every channel by s (clamped to [0, 255] per channel).
func (c RGBW) Scale(s float32) RGBW {
	return RGBW{scale8(c.R, s), scale8(c.G, s), scale8(c.B, s), scale8(c.W, s)}
}

// Scale8 multiplies every channel by b/255 in integer arithmetic: 255 leaves
// c unchanged and 0 gives black. It suits brightness control on cores
// without an FPU.
func (c RGBW) Scale8(b uint8) RGBW {
	s := uint16(b) + 1
	return RGBW{
		uint8(uint16(c.R) * s >> 8),
		uint8(uint16(c.G) * s >> 8),
		uint8(uint16(c.B) * s >> 8),
		uint8(uint16(c.W) * s >> 8),
	}
}

// Lerp linearly interpolates every channel toward b. t is clamped to [0,1].
func (c RGBW) Lerp(b RGBW, t float32) RGBW {
	t = clamp01(t)
	return RGBW{lerp8(c.R, b.R, t), lerp8(c.G, b.G, t), lerp8(c.B, b.B, t), lerp8(c.W, b.W, t)}
}
