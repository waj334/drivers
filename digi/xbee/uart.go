package xbee

import (
	"time"

	"pkg.si-go.dev/chip/core/hal/uart"
)

// UART is a FrameTransport over a serial port in API mode 1, or API mode 2
// (escaped) when Escaped is set.
type UART[U uart.UART] struct {
	port U
	dec  decoder
	rx   [64]byte
	pos  int
	end  int
	tx   [maxWireLen]byte
}

var _ FrameTransport = (*UART[uart.UART])(nil)

// NewUART returns a transport on port. escaped selects API mode 2 (AP=2).
func NewUART[U uart.UART](port U, escaped bool) *UART[U] {
	t := &UART[U]{port: port}
	t.dec.escaped = escaped
	return t
}

// BadFrames returns the number of frames dropped for a bad checksum or length.
func (t *UART[U]) BadFrames() uint32 { return t.dec.BadFrames }

// WriteFrame sends one frame and waits until it has left the port.
func (t *UART[U]) WriteFrame(data []byte, deadline time.Time) error {
	n, err := encodeFrame(t.tx[:], data, t.dec.escaped)
	if err != nil {
		return err
	}
	if _, err := t.port.Write(t.tx[:n]); err != nil {
		return err
	}
	return t.port.Flush()
}

// ReadFrame returns the next valid frame. uart.UART.Read has no deadline, so
// it reads only what Buffered reports and polls until deadline.
func (t *UART[U]) ReadFrame(dst []byte, deadline time.Time) (int, error) {
	for {
		for t.pos < t.end {
			b := t.rx[t.pos]
			t.pos++
			if t.dec.feed(b) {
				f := t.dec.frame()
				if len(f) > len(dst) {
					return 0, ErrShortBuffer
				}
				return copy(dst, f), nil
			}
		}
		if avail := t.port.Buffered(); avail > 0 {
			if avail > len(t.rx) {
				avail = len(t.rx)
			}
			n, err := t.port.Read(t.rx[:avail])
			if err != nil {
				return 0, err
			}
			t.pos, t.end = 0, n
			continue
		}
		if !time.Now().Before(deadline) {
			return 0, ErrTimeout
		}
		time.Sleep(pollInterval)
	}
}
