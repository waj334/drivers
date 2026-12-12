package ws2812

// Transport sends bytes to a strip with WS2812 bit timing: each byte most
// significant bit first, bytes in the order given, every bit an 800 kHz
// high-then-low pulse whose high time encodes its value.
//
// Transmit returns once the last bit of buf has left the data line and the
// line is idling low. It must not insert a gap of more than a few
// microseconds between bits, or the strip may latch mid-frame. It does not
// wait for the latch gap after the frame: Device does that.
//
// Transmit is not called concurrently. Implementations live beside the
// peripheral that produces the waveform: SPI in this package, RP2350 PIO in
// pkg.si-go.dev/drivers/worldsemi/ws2812/pio.
type Transport interface {
	Transmit(buf []byte) error
}
