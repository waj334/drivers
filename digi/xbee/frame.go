// Package xbee implements the Digi XBee 3 API frame protocol over UART or
// SPI. One transport and API layer serves the Zigbee, 802.15.4 and Thread
// firmwares; the per-firmware packages (xbee/zigbee) put the portable
// protocol contracts on top.
//
// API frames are 0x7E, a big-endian 16-bit length, the frame data (API
// identifier first) and a checksum, 0xFF minus the low byte of the sum of the
// frame data. In API mode 2 (UART only) every byte after the delimiter that
// is 0x7E, 0x7D, 0x11 or 0x13 is sent as 0x7D followed by the byte XOR 0x20.
package xbee

import (
	"errors"
	"time"
)

// MaxFrameData bounds the frame data (API identifier through the last
// payload byte) this package sends or accepts.
const MaxFrameData = 300

const (
	startDelimiter = 0x7E
	escapeByte     = 0x7D
	xon            = 0x11
	xoff           = 0x13
)

// Errors.
var (
	ErrTimeout       = errors.New("xbee: timeout")
	ErrFrameTooLarge = errors.New("xbee: frame exceeds MaxFrameData")
	ErrShortBuffer   = errors.New("xbee: buffer too small for frame")
	ErrOverflow      = errors.New("xbee: receive queue overflow, frames dropped")
	ErrModemReset    = errors.New("xbee: module reset during request")
	ErrNoFrameID     = errors.New("xbee: no free frame ID")
)

// FrameTransport moves API frame data to and from the module. WriteFrame
// adds the delimiter, length and checksum (and escaping); ReadFrame strips
// them, drops frames with a bad checksum and returns the next frame's data.
type FrameTransport interface {
	WriteFrame(data []byte, deadline time.Time) error
	ReadFrame(dst []byte, deadline time.Time) (int, error)
}

func needsEscape(b byte) bool {
	return b == startDelimiter || b == escapeByte || b == xon || b == xoff
}

// encodeFrame writes the wire form of data into dst and returns its length.
func encodeFrame(dst, data []byte, escaped bool) (int, error) {
	if len(data) == 0 || len(data) > MaxFrameData {
		return 0, ErrFrameTooLarge
	}
	p := 0
	put := func(b byte) bool {
		if escaped && needsEscape(b) {
			if p+2 > len(dst) {
				return false
			}
			dst[p], dst[p+1] = escapeByte, b^0x20
			p += 2
			return true
		}
		if p >= len(dst) {
			return false
		}
		dst[p] = b
		p++
		return true
	}
	if len(dst) == 0 {
		return 0, ErrShortBuffer
	}
	dst[0] = startDelimiter
	p = 1
	var sum byte
	ok := put(byte(len(data)>>8)) && put(byte(len(data)))
	for _, b := range data {
		sum += b
		ok = ok && put(b)
	}
	ok = ok && put(0xFF-sum)
	if !ok {
		return 0, ErrShortBuffer
	}
	return p, nil
}

// maxWireLen is the largest wire form of a MaxFrameData frame.
const maxWireLen = 1 + 2*(2+MaxFrameData+1)

type decodeState uint8

const (
	stateIdle decodeState = iota
	stateLenHi
	stateLenLo
	stateData
	stateChecksum
)

// decoder reassembles frames from wire bytes one byte at a time.
type decoder struct {
	escaped bool
	state   decodeState
	esc     bool
	length  int
	n       int
	sum     byte
	buf     [MaxFrameData]byte
	// BadFrames counts frames dropped for a bad checksum or length.
	BadFrames uint32
}

// inFrame reports whether a frame has started but not completed.
func (d *decoder) inFrame() bool { return d.state != stateIdle }

// feed consumes one wire byte. It returns true when b completed a valid
// frame, whose data is d.buf[:d.length] until the next feed.
func (d *decoder) feed(b byte) bool {
	if b == startDelimiter && (d.escaped || d.state == stateIdle) {
		if d.state != stateIdle {
			d.BadFrames++
		}
		d.state, d.esc = stateLenHi, false
		return false
	}
	if d.state == stateIdle {
		return false
	}
	if d.escaped {
		if b == escapeByte {
			d.esc = true
			return false
		}
		if d.esc {
			b ^= 0x20
			d.esc = false
		}
	}
	switch d.state {
	case stateLenHi:
		d.length = int(b) << 8
		d.state = stateLenLo
	case stateLenLo:
		d.length |= int(b)
		if d.length == 0 || d.length > MaxFrameData {
			d.BadFrames++
			d.state = stateIdle
			return false
		}
		d.n, d.sum = 0, 0
		d.state = stateData
	case stateData:
		d.buf[d.n] = b
		d.n++
		d.sum += b
		if d.n == d.length {
			d.state = stateChecksum
		}
	case stateChecksum:
		d.state = stateIdle
		if d.sum+b == 0xFF {
			return true
		}
		d.BadFrames++
	}
	return false
}

// frame returns the data of the frame feed just completed.
func (d *decoder) frame() []byte { return d.buf[:d.length] }

// pollInterval is how long transports sleep between polls of an idle
// module.
const pollInterval = 200 * time.Microsecond
