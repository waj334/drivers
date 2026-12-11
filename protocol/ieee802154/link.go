package ieee802154

import "time"

// Link is the MAC data service an upper-layer stack (Thread, Zigbee) needs
// from an IEEE 802.15.4 radio. Stacks take it as a type parameter, so calls
// are direct.
//
// Channel selection, CCA and energy scans are not part of Link; they stay
// methods on the concrete radio type.
type Link interface {
	// PANID returns the PAN the link filters on.
	PANID() uint16
	// ShortAddr returns the link's 16-bit short address.
	ShortAddr() uint16
	// ExtendedAddr returns the link's EUI-64 (big-endian, as in Frame).
	ExtendedAddr() [8]byte
	// NextSeq allocates the next MAC data sequence number.
	NextSeq() uint8
	// TransmitFrame sends f, with CSMA-CA and, when f.AckRequest is set,
	// acknowledgment and retries. It borrows f and f.Payload until it
	// returns.
	TransmitFrame(f *Frame) error
	// ReceiveFrame waits up to timeout for a frame that passes the link's
	// address filter. The returned Payload is owned by the caller. It returns
	// ErrTimeout when the timeout expires.
	ReceiveFrame(timeout time.Duration) (Frame, error)
}
