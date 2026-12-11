package ieee802154

import (
	"errors"
	"time"
)

// Errors shared by the payload-level contract.
var (
	ErrShortBuffer = errors.New("ieee802154: receive buffer too small")
	ErrUnsupported = errors.New("ieee802154: option not supported by this backend")
)

// Address is a MAC address with its PAN: AddrShort uses Short, AddrExtended
// uses Ext (big-endian EUI-64, as in Frame).
type Address struct {
	Mode  AddrMode
	PANID uint16
	Short uint16
	Ext   [8]byte
}

// BroadcastAddress returns the short broadcast address 0xFFFF on pan.
func BroadcastAddress(pan uint16) Address {
	return Address{Mode: AddrShort, PANID: pan, Short: BroadcastShortAddr}
}

// IsBroadcast reports whether a is the short broadcast address.
func (a Address) IsBroadcast() bool { return a.Mode == AddrShort && a.Short == BroadcastShortAddr }

// DataOptions modify one SendData call.
type DataOptions uint8

const (
	// DataNoAck sends without requesting a MAC acknowledgment.
	DataNoAck DataOptions = 1 << iota
	// DataAllPANs sends to destination PAN 0xFFFF.
	DataAllPANs
)

// DataIndication describes one received payload. Optional fields carry a
// validity flag; Src is always present.
type DataIndication struct {
	Src       Address
	Broadcast bool // sent to the broadcast address
	HasRSSI   bool
	RSSI      int8
	HasLQI    bool
	LQI       uint8
}

// Data is the payload-level IEEE 802.15.4 contract, for backends that own
// the MAC header (an XBee in 802.15.4 mode) and for applications that only
// exchange payloads. Host stacks that need frame control use Link instead;
// DataOverLink adapts any Link to Data.
//
// MAC security is not part of this contract: it is configured on the
// backend or done by a host stack above Link.
type Data interface {
	// SendData transmits payload to dst. It returns when the backend's
	// transmission completed: ErrNoAck when an acknowledged send was not
	// acknowledged, ErrUnsupported for an option the backend lacks.
	SendData(dst Address, payload []byte, opts DataOptions) error
	// ReceiveData waits up to timeout for a payload addressed to this
	// node or broadcast, copies it into dst and returns its length.
	// It returns ErrTimeout, or ErrShortBuffer (dropping the payload) when
	// dst is too small.
	ReceiveData(dst []byte, timeout time.Duration) (DataIndication, int, error)
}

// DataOverLink implements Data on a frame-level Link by building and parsing
// MAC data frames.
type DataOverLink[L Link] struct {
	link L
}

var _ Data = (*DataOverLink[Link])(nil)

// NewDataOverLink returns a Data adapter over link.
func NewDataOverLink[L Link](link L) *DataOverLink[L] { return &DataOverLink[L]{link: link} }

// SendData builds a data frame from the link's own address to dst and
// transmits it. A broadcast is never acknowledged.
func (d *DataOverLink[L]) SendData(dst Address, payload []byte, opts DataOptions) error {
	if dst.Mode != AddrShort && dst.Mode != AddrExtended {
		return ErrMalformedFrame
	}
	pan := d.link.PANID()
	f := Frame{
		Type:       FrameData,
		AckRequest: opts&DataNoAck == 0 && !dst.IsBroadcast(),
		Seq:        d.link.NextSeq(),
		DstMode:    dst.Mode,
		DstPANID:   dst.PANID,
		DstShort:   dst.Short,
		DstExt:     dst.Ext,
		SrcPANID:   pan,
		Payload:    payload,
	}
	if opts&DataAllPANs != 0 {
		f.DstPANID = 0xFFFF
	}
	f.PANIDCompression = f.DstPANID == pan
	if short := d.link.ShortAddr(); short < 0xFFFE {
		f.SrcMode, f.SrcShort = AddrShort, short
	} else {
		f.SrcMode, f.SrcExt = AddrExtended, d.link.ExtendedAddr()
	}
	return d.link.TransmitFrame(&f)
}

// ReceiveData returns the next data frame addressed to the link (by short
// or extended address) or to the broadcast address. Other frame types are
// skipped.
func (d *DataOverLink[L]) ReceiveData(dst []byte, timeout time.Duration) (DataIndication, int, error) {
	deadline := time.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return DataIndication{}, 0, ErrTimeout
		}
		f, err := d.link.ReceiveFrame(rem)
		if err != nil {
			return DataIndication{}, 0, err
		}
		if f.Type != FrameData || f.SrcMode == AddrNone {
			continue
		}
		bcast := f.DstMode == AddrShort && f.DstShort == BroadcastShortAddr
		switch {
		case bcast:
		case f.DstMode == AddrShort && f.DstShort == d.link.ShortAddr():
		case f.DstMode == AddrExtended && f.DstExt == d.link.ExtendedAddr():
		default:
			continue
		}
		ind := DataIndication{
			Src:       Address{Mode: f.SrcMode, PANID: f.SrcPANID, Short: f.SrcShort, Ext: f.SrcExt},
			Broadcast: bcast,
			HasRSSI:   true,
			RSSI:      f.RSSI,
			HasLQI:    true,
			LQI:       f.LQI,
		}
		if len(f.Payload) > len(dst) {
			return ind, 0, ErrShortBuffer
		}
		return ind, copy(dst, f.Payload), nil
	}
}
