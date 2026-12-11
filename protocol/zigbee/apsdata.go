package zigbee

import (
	"errors"
	"sync"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

// Errors of the APS data contract.
var (
	// ErrUnsupported reports a destination kind or option the backend
	// cannot provide (for example a group send on the host node).
	ErrUnsupported = errors.New("zigbee: not supported by this backend")
	// ErrShortBuffer reports a receive buffer too small for the payload;
	// the indication is dropped.
	ErrShortBuffer = errors.New("zigbee: receive buffer too small")
	// ErrDeliveryFailed reports a send the backend completed with a failure
	// status (no route, no APS ACK, address not found).
	ErrDeliveryFailed = errors.New("zigbee: delivery failed")
	// ErrQueueOverflow reports indications dropped because the backend's
	// bounded queue was full; the next receive succeeds again.
	ErrQueueOverflow = errors.New("zigbee: indication queue overflow")
	// ErrInvalidEndpoint reports an endpoint the backend cannot use.
	ErrInvalidEndpoint = errors.New("zigbee: invalid or reserved endpoint")
	// ErrTimeout is the receive timeout. It is ieee802154.ErrTimeout, so the
	// host node and module backends report the same value.
	ErrTimeout = ieee802154.ErrTimeout
)

// Peer identifies a remote node by short address, IEEE address or both.
type Peer struct {
	Short    uint16
	IEEE     [8]byte // big-endian EUI-64
	HasShort bool
	HasIEEE  bool
}

// DestKind selects how an APS data request is addressed.
type DestKind uint8

const (
	DestUnicast   DestKind = iota // to Dest.Peer
	DestBroadcast                 // to Dest.Broadcast (0xFFFC, 0xFFFD or 0xFFFF)
	DestGroup                     // to Dest.Group
)

// Dest is the destination of an APS data request.
type Dest struct {
	Kind      DestKind
	Peer      Peer
	Broadcast uint16
	Group     uint16
}

// UnicastShort, UnicastIEEE, BroadcastTo and GroupDest build destinations.
func UnicastShort(short uint16) Dest {
	return Dest{Kind: DestUnicast, Peer: Peer{Short: short, HasShort: true}}
}
func UnicastIEEE(ieee [8]byte) Dest {
	return Dest{Kind: DestUnicast, Peer: Peer{IEEE: ieee, HasIEEE: true}}
}
func BroadcastTo(addr uint16) Dest { return Dest{Kind: DestBroadcast, Broadcast: addr} }
func GroupDest(group uint16) Dest  { return Dest{Kind: DestGroup, Group: group} }

func (d Dest) valid() bool {
	switch d.Kind {
	case DestUnicast:
		return d.Peer.HasShort || d.Peer.HasIEEE
	case DestBroadcast:
		return d.Broadcast >= BroadcastAllRoutersCoord && d.Broadcast != 0xFFFE
	case DestGroup:
		return true
	}
	return false
}

// TxOptions modify one APS data request.
type TxOptions uint8

const (
	// TxNoRetry disables APS retries.
	TxNoRetry TxOptions = 1 << iota
	// TxAPSEncrypt applies APS (link key) security in addition to NWK security.
	TxAPSEncrypt
)

// DataRequest is one APS data request. SrcEndpoint 0 selects the backend's
// default endpoint. A backend that discovers the destination's short
// address (for an IEEE unicast) writes it back into Dst.Peer.
type DataRequest struct {
	Dst         Dest
	DstEndpoint uint8
	SrcEndpoint uint8
	ProfileID   uint16
	ClusterID   uint16
	Options     TxOptions
	Payload     []byte
}

// Indication describes one received APS data frame. Profile, cluster and
// endpoints are always present, as is at least one of the source
// addresses; the other fields carry validity flags.
type Indication struct {
	Src         Peer
	DstEndpoint uint8
	SrcEndpoint uint8
	ProfileID   uint16
	ClusterID   uint16

	Broadcast  bool // sent to a broadcast address
	HasGroup   bool
	Group      uint16
	HasLQI     bool
	LQI        uint8
	HasRSSI    bool
	RSSI       int8
	HasSecured bool
	APSSecured bool // APS (link key) security was applied
}

// APSData is the Zigbee application data contract (APSDE-DATA). It is
// implemented by the host node (NodeAPS) and by network co-processors
// (XBee 3, EZSP, Z-Stack ZNP, deCONZ).
type APSData interface {
	// SendAPSData sends req and returns when the backend reports the
	// transmission complete: ErrDeliveryFailed for a failure status,
	// ErrUnsupported for a destination kind or option it cannot provide.
	SendAPSData(req *DataRequest) error
	// ReceiveAPSData waits up to timeout for an indication, copies its
	// payload into dst and returns its length.
	ReceiveAPSData(dst []byte, timeout time.Duration) (Indication, int, error)
}

// SimpleDescriptor describes an application endpoint (Zigbee spec
// 2.3.2.5).
type SimpleDescriptor struct {
	Endpoint      uint8
	ProfileID     uint16
	DeviceID      uint16
	DeviceVersion uint8
	InClusters    []uint16
	OutClusters   []uint16
}

// EndpointRegistrar is implemented by backends that must know an
// application endpoint before delivering its traffic. It is separate from
// APSData because every backend does it differently.
type EndpointRegistrar interface {
	RegisterEndpoint(d SimpleDescriptor) error
}

// maxNodeEndpoints bounds the host node adapter's endpoint table.
const maxNodeEndpoints = 8

// NodeAPS implements APSData and EndpointRegistrar on a host Node.
//
// The node has no APS security, no group table and no address discovery,
// so group destinations, TxAPSEncrypt and unicast without a short address
// return ErrUnsupported. TxNoRetry is accepted: the node has no APS retries.
// Once any endpoint is registered, only frames for registered endpoints (and
// the broadcast endpoint 0xFF) are delivered.
type NodeAPS[LinkT ieee802154.Link, B aes.Block] struct {
	node *Node[LinkT, B]
	mu   sync.Mutex
	eps  [maxNodeEndpoints]uint8
	nEPs int
}

var _ interface {
	APSData
	EndpointRegistrar
} = (*NodeAPS[ieee802154.Link, aes.Software])(nil)

// NewNodeAPS returns the APS data service of node.
func NewNodeAPS[LinkT ieee802154.Link, B aes.Block](node *Node[LinkT, B]) *NodeAPS[LinkT, B] {
	return &NodeAPS[LinkT, B]{node: node}
}

// RegisterEndpoint adds d.Endpoint (1..240) to the delivered endpoints.
func (a *NodeAPS[LinkT, B]) RegisterEndpoint(d SimpleDescriptor) error {
	if d.Endpoint == 0 || d.Endpoint > 240 {
		return ErrInvalidEndpoint
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ep := range a.eps[:a.nEPs] {
		if ep == d.Endpoint {
			return nil
		}
	}
	if a.nEPs == len(a.eps) {
		return ErrInvalidEndpoint
	}
	a.eps[a.nEPs] = d.Endpoint
	a.nEPs++
	return nil
}

func (a *NodeAPS[LinkT, B]) accepts(ep uint8) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.nEPs == 0 || ep == 0xFF {
		return true
	}
	for _, e := range a.eps[:a.nEPs] {
		if e == ep {
			return true
		}
	}
	return false
}

// SendAPSData sends req through the node's NWK layer.
func (a *NodeAPS[LinkT, B]) SendAPSData(req *DataRequest) error {
	if !req.Dst.valid() {
		return ErrUnsupported
	}
	if req.Options&TxAPSEncrypt != 0 || req.Dst.Kind == DestGroup {
		return ErrUnsupported
	}
	dst := req.Dst.Broadcast
	if req.Dst.Kind == DestUnicast {
		if !req.Dst.Peer.HasShort {
			return ErrUnsupported
		}
		dst = req.Dst.Peer.Short
	}
	return a.node.sendAPS(dst, req.DstEndpoint, req.SrcEndpoint, req.ProfileID, req.ClusterID, req.Payload)
}

// ReceiveAPSData returns the next APS data frame for an accepted endpoint.
func (a *NodeAPS[LinkT, B]) ReceiveAPSData(dst []byte, timeout time.Duration) (Indication, int, error) {
	deadline := time.Now().Add(timeout)
	for {
		ind, err := a.node.receiveAPS(deadline)
		if err != nil {
			return Indication{}, 0, err
		}
		if !a.accepts(ind.APS.DstEndpoint) {
			continue
		}
		out := Indication{
			Src:         Peer{Short: ind.NWK.SrcShort, HasShort: true},
			DstEndpoint: ind.APS.DstEndpoint,
			SrcEndpoint: ind.APS.SrcEndpoint,
			ProfileID:   ind.APS.ProfileID,
			ClusterID:   ind.APS.ClusterID,
			Broadcast:   ind.NWK.DstShort >= BroadcastAllRoutersCoord,
			HasLQI:      true,
			LQI:         ind.LQI,
			HasRSSI:     true,
			RSSI:        ind.RSSI,
			HasSecured:  true,
		}
		if ind.NWK.AuxSrcIEEE != ([8]byte{}) {
			out.Src.IEEE, out.Src.HasIEEE = ind.NWK.AuxSrcIEEE, true
		}
		if ind.APS.DeliveryMode == APSDeliveryGroup {
			out.HasGroup, out.Group = true, ind.APS.GroupAddr
		}
		if len(ind.APS.Payload) > len(dst) {
			return out, 0, ErrShortBuffer
		}
		return out, copy(dst, ind.APS.Payload), nil
	}
}
