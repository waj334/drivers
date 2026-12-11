package xbee

import (
	"time"

	"pkg.si-go.dev/chip/core/hal/pin"
	"pkg.si-go.dev/chip/core/hal/spi"
)

// MaxSPIFrequency is the highest SCK rate the XBee 3 SPI slave supports.
const MaxSPIFrequency = 5_000_000

// spiQueueLen bounds the frames that arrive on MISO while the host is
// writing and have not been read yet.
const spiQueueLen = 4

// SPI is a FrameTransport over the XBee SPI slave port (API mode 1 only).
// The driver owns nSSEL (cs) and watches nATTN (attn), which the module
// pulls low while it has data to send.
//
// SPI is full duplex: every byte written also clocks a byte out of the
// module. Frames that arrive during a write are queued (up to spiQueueLen;
// beyond that they are dropped and the next ReadFrame returns ErrOverflow).
type SPI[S spi.SPI, P pin.Pin[P]] struct {
	bus      S
	cs, attn P
	dec      decoder
	queue    [spiQueueLen]struct {
		n    int
		data [MaxFrameData]byte
	}
	head, count int
	overflow    bool
	tx          [maxWireLen]byte
	rx          [maxWireLen]byte
}

// NewSPI configures bus (mode 0, at most 5 MHz), cs as an output held high
// and attn as an input with pull-up, and returns the transport.
func NewSPI[S spi.SPI, P pin.Pin[P]](bus S, cs, attn P) (*SPI[S, P], error) {
	if err := bus.SetMode(spi.Mode0); err != nil {
		return nil, err
	}
	if _, err := bus.SetFrequency(MaxSPIFrequency); err != nil {
		return nil, err
	}
	cs.SetMode(pin.Output)
	cs.High()
	attn.SetMode(pin.Input)
	attn.SetPullMode(pin.PullUp)
	return &SPI[S, P]{bus: bus, cs: cs, attn: attn}, nil
}

// BadFrames returns the number of frames dropped for a bad checksum or length.
func (t *SPI[S, P]) BadFrames() uint32 { return t.dec.BadFrames }

func (t *SPI[S, P]) attnAsserted() bool { return !t.attn.Get() }

// absorb feeds received bytes into the decoder and queues complete frames.
func (t *SPI[S, P]) absorb(b []byte) {
	for _, c := range b {
		if !t.dec.feed(c) {
			continue
		}
		if t.count == spiQueueLen {
			t.overflow = true
			continue
		}
		slot := &t.queue[(t.head+t.count)%spiQueueLen]
		slot.n = copy(slot.data[:], t.dec.frame())
		t.count++
	}
}

// drain clocks 0x00 while nATTN is asserted or a frame is partly received.
// It is called with cs asserted.
func (t *SPI[S, P]) drain(deadline time.Time) error {
	const chunk = 16
	for t.attnAsserted() || t.dec.inFrame() {
		if !time.Now().Before(deadline) {
			return ErrTimeout
		}
		if err := t.bus.Transfer(nil, t.rx[:chunk]); err != nil {
			return err
		}
		t.absorb(t.rx[:chunk])
	}
	return nil
}

// WriteFrame sends one frame. Any frame the module sends meanwhile, even one
// that begins in the middle of the write and ends after it, is queued.
func (t *SPI[S, P]) WriteFrame(data []byte, deadline time.Time) error {
	n, err := encodeFrame(t.tx[:], data, false)
	if err != nil {
		return err
	}
	t.cs.Low()
	defer t.cs.High()
	if err := t.bus.Transfer(t.tx[:n], t.rx[:n]); err != nil {
		return err
	}
	t.absorb(t.rx[:n])
	return t.drain(deadline)
}

// ReadFrame returns the oldest queued frame, or clocks the next one out of
// the module once it asserts nATTN.
func (t *SPI[S, P]) ReadFrame(dst []byte, deadline time.Time) (int, error) {
	for {
		if t.overflow {
			t.overflow = false
			return 0, ErrOverflow
		}
		if t.count > 0 {
			slot := &t.queue[t.head]
			t.head = (t.head + 1) % spiQueueLen
			t.count--
			if slot.n > len(dst) {
				return 0, ErrShortBuffer
			}
			return copy(dst, slot.data[:slot.n]), nil
		}
		if t.attnAsserted() {
			t.cs.Low()
			err := t.drain(deadline)
			t.cs.High()
			if err != nil {
				return 0, err
			}
			continue
		}
		if !time.Now().Before(deadline) {
			return 0, ErrTimeout
		}
		time.Sleep(pollInterval)
	}
}
