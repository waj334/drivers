// Package zigbee puts the portable Zigbee APS data contract
// (pkg.si-go.dev/drivers/protocol/zigbee.APSData and EndpointRegistrar) on
// an XBee 3 running the Zigbee firmware, through explicit addressing frames
// (0x11 request, 0x8B status, 0x91 indication).
//
// The module must be in API mode with AO=1 so that it delivers 0x91
// explicit indications.
package zigbee

import (
	"sync"
	"time"

	"pkg.si-go.dev/drivers/digi/xbee"
	pzigbee "pkg.si-go.dev/drivers/protocol/zigbee"
)

// Transmit options of the 0x11 frame.
const (
	txOptDisableRetries = 0x01
	txOptMulticast      = 0x08
	txOptAPSEncrypt     = 0x20
)

// Receive options of the 0x91 frame.
const (
	rxOptBroadcast    = 0x02
	rxOptAPSEncrypted = 0x20
)

// Reserved by Digi: endpoints 0xE3..0xE8 and profile 0xC105.
const (
	reservedEPFirst = 0xE3
	reservedEPLast  = 0xE8
	DigiProfile     = 0xC105
)

// DefaultTimeout bounds a send that waits for its 0x8B status.
const DefaultTimeout = 5 * time.Second

const maxEndpoints = 8

// maxPayload keeps the 0x11 frame within xbee.MaxFrameData.
const maxPayload = xbee.MaxFrameData - 20

// Device is an XBee 3 Zigbee module seen as an APSData backend.
type Device[T xbee.FrameTransport] struct {
	api *xbee.API[T]
	// SrcEndpoint is used when a request leaves SrcEndpoint 0.
	SrcEndpoint uint8
	// Timeout bounds each send; zero selects DefaultTimeout.
	Timeout time.Duration

	mu   sync.Mutex
	eps  [maxEndpoints]uint8
	nEPs int
	tx   [xbee.MaxFrameData]byte
	rx   [xbee.MaxFrameData]byte
}

var _ interface {
	pzigbee.APSData
	pzigbee.EndpointRegistrar
} = (*Device[xbee.FrameTransport])(nil)

// New returns a Zigbee APS backend on api. srcEndpoint is the default
// source endpoint.
func New[T xbee.FrameTransport](api *xbee.API[T], srcEndpoint uint8) *Device[T] {
	return &Device[T]{api: api, SrcEndpoint: srcEndpoint}
}

// RegisterEndpoint records d.Endpoint. The module needs no registration
// with AO=1, so this only checks the endpoint: 1..240, outside Digi's
// reserved 0xE3..0xE8, and not on Digi's profile 0xC105. Once any endpoint
// is registered, only indications for registered endpoints (and the
// broadcast endpoint 0xFF) are delivered.
func (d *Device[T]) RegisterEndpoint(sd pzigbee.SimpleDescriptor) error {
	ep := sd.Endpoint
	if ep == 0 || ep > 240 || (ep >= reservedEPFirst && ep <= reservedEPLast) || sd.ProfileID == DigiProfile {
		return pzigbee.ErrInvalidEndpoint
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.eps[:d.nEPs] {
		if e == ep {
			return nil
		}
	}
	if d.nEPs == len(d.eps) {
		return pzigbee.ErrInvalidEndpoint
	}
	d.eps[d.nEPs] = ep
	d.nEPs++
	return nil
}

func (d *Device[T]) accepts(ep uint8) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.nEPs == 0 || ep == 0xFF {
		return true
	}
	for _, e := range d.eps[:d.nEPs] {
		if e == ep {
			return true
		}
	}
	return false
}

func put64(dst []byte, v [8]byte) { copy(dst, v[:]) }

// SendAPSData sends req as a 0x11 explicit addressing request and waits for
// its 0x8B status. For a unicast, the short address the module reports is
// written back into req.Dst.Peer.
func (d *Device[T]) SendAPSData(req *pzigbee.DataRequest) error {
	if len(req.Payload) > maxPayload {
		return xbee.ErrFrameTooLarge
	}
	f := d.tx[:]
	f[0] = xbee.FrameExplicitRequest
	unknown64 := [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	var opts byte
	switch req.Dst.Kind {
	case pzigbee.DestUnicast:
		p := req.Dst.Peer
		switch {
		case p.HasIEEE && p.HasShort:
			put64(f[2:10], p.IEEE)
			f[10], f[11] = byte(p.Short>>8), byte(p.Short)
		case p.HasIEEE:
			put64(f[2:10], p.IEEE)
			f[10], f[11] = 0xFF, 0xFE
		case p.HasShort:
			put64(f[2:10], unknown64)
			f[10], f[11] = byte(p.Short>>8), byte(p.Short)
		default:
			return pzigbee.ErrUnsupported
		}
	case pzigbee.DestBroadcast:
		b := req.Dst.Broadcast
		if b < pzigbee.BroadcastAllRoutersCoord || b == 0xFFFE {
			return pzigbee.ErrUnsupported
		}
		put64(f[2:10], [8]byte{6: 0xFF, 7: 0xFF})
		f[10], f[11] = byte(b>>8), byte(b)
	case pzigbee.DestGroup:
		put64(f[2:10], unknown64)
		f[10], f[11] = byte(req.Dst.Group>>8), byte(req.Dst.Group)
		opts |= txOptMulticast
	default:
		return pzigbee.ErrUnsupported
	}
	src := req.SrcEndpoint
	if src == 0 {
		src = d.SrcEndpoint
	}
	f[12], f[13] = src, req.DstEndpoint
	f[14], f[15] = byte(req.ClusterID>>8), byte(req.ClusterID)
	f[16], f[17] = byte(req.ProfileID>>8), byte(req.ProfileID)
	f[18] = 0 // broadcast radius: module default
	if req.Options&pzigbee.TxNoRetry != 0 {
		opts |= txOptDisableRetries
	}
	if req.Options&pzigbee.TxAPSEncrypt != 0 {
		opts |= txOptAPSEncrypt
	}
	f[19] = opts
	n := 20 + copy(f[20:], req.Payload)

	timeout := d.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	st, err := d.api.Request(f[:n], time.Now().Add(timeout))
	if err == xbee.ErrTimeout {
		return pzigbee.ErrTimeout
	}
	if err != nil {
		return err
	}
	if st.Delivery != xbee.DeliveryStatusSuccess {
		return pzigbee.ErrDeliveryFailed
	}
	if req.Dst.Kind == pzigbee.DestUnicast && st.Dst16 < 0xFFF8 {
		req.Dst.Peer.Short, req.Dst.Peer.HasShort = st.Dst16, true
	}
	return nil
}

// ReceiveAPSData returns the next 0x91 explicit indication for an accepted
// endpoint. The module reports neither LQI nor group ID.
func (d *Device[T]) ReceiveAPSData(dst []byte, timeout time.Duration) (pzigbee.Indication, int, error) {
	deadline := time.Now().Add(timeout)
	for {
		n, err := d.api.Receive(d.rx[:], deadline)
		switch err {
		case nil:
		case xbee.ErrTimeout:
			return pzigbee.Indication{}, 0, pzigbee.ErrTimeout
		case xbee.ErrOverflow:
			return pzigbee.Indication{}, 0, pzigbee.ErrQueueOverflow
		default:
			return pzigbee.Indication{}, 0, err
		}
		f := d.rx[:n]
		if len(f) < 18 || f[0] != xbee.FrameExplicitRxInd {
			continue
		}
		ind := pzigbee.Indication{
			SrcEndpoint: f[11],
			DstEndpoint: f[12],
			ClusterID:   uint16(f[13])<<8 | uint16(f[14]),
			ProfileID:   uint16(f[15])<<8 | uint16(f[16]),
			Broadcast:   f[17]&rxOptBroadcast != 0,
			HasSecured:  true,
			APSSecured:  f[17]&rxOptAPSEncrypted != 0,
		}
		copy(ind.Src.IEEE[:], f[1:9])
		ind.Src.HasIEEE = ind.Src.IEEE != [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
		if s := uint16(f[9])<<8 | uint16(f[10]); s != 0xFFFE {
			ind.Src.Short, ind.Src.HasShort = s, true
		}
		if !d.accepts(ind.DstEndpoint) {
			continue
		}
		payload := f[18:]
		if len(payload) > len(dst) {
			return ind, 0, pzigbee.ErrShortBuffer
		}
		return ind, copy(dst, payload), nil
	}
}
