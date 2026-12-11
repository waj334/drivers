package thread

import (
	"errors"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

// Errors of the UDP service contract.
var (
	ErrNoRoute     = errors.New("thread: no MAC destination for IPv6 address")
	ErrShortBuffer = errors.New("thread: receive buffer too small")
)

// UDPIndication describes one received UDP datagram.
type UDPIndication struct {
	Src, Dst         [16]byte
	SrcPort, DstPort uint16
	HopLimit         uint8
}

// UDP is the Thread application data contract: UDP datagrams to and from
// IPv6 addresses. It is implemented by the host stack (Node.UDP) and by
// modules that run Thread themselves (an XBee 3 in Thread mode, a Spinel
// NCP).
type UDP interface {
	// SendUDP sends payload from srcPort to dst:dstPort. It returns when
	// the backend's transmission completed, or ErrNoRoute when dst cannot
	// be reached.
	SendUDP(dst [16]byte, dstPort, srcPort uint16, payload []byte) error
	// ReceiveUDP waits up to timeout for a datagram, copies its payload
	// into dst and returns its length. It returns ErrShortBuffer (dropping
	// the datagram) when dst is too small.
	ReceiveUDP(dst []byte, timeout time.Duration) (UDPIndication, int, error)
}

// ResolveMAC maps an IPv6 destination to the 802.15.4 destination the node
// can reach directly. The node has no routing and no address queries, so
// only these resolve:
//   - ff02::1 and ff03::1: the broadcast short address;
//   - an RLOC IID (0000:00ff:fe00:xxxx) under fe80::/64 or the mesh-local
//     prefix: the short address xxxx;
//   - any other link-local IID: the extended address it encodes.
//
// Everything else returns ErrNoRoute. ext is nil for short destinations.
func (n *Node[LinkT, B]) ResolveMAC(dst [16]byte) (short uint16, ext *[8]byte, err error) {
	if dst == LinkLocalAllNodes || dst == realmLocalAllNodes {
		return ieee802154.BroadcastShortAddr, nil, nil
	}
	ll := isLinkLocal64(dst)
	if !ll && !hasPrefix64(dst, n.netCfg.MeshLocalPrefix) {
		return 0, nil, ErrNoRoute
	}
	if s, ok := isShortIID(dst[8:16]); ok {
		return s, nil, nil
	}
	if ll {
		var iid [8]byte
		copy(iid[:], dst[8:16])
		e := IIDToEUI64(iid)
		return 0, &e, nil
	}
	return 0, nil, ErrNoRoute
}

var realmLocalAllNodes = [16]byte{0: 0xFF, 1: 0x03, 15: 0x01}

// NodeUDP implements UDP on a host Node by resolving each IPv6 destination
// to a MAC destination with ResolveMAC.
type NodeUDP[LinkT ieee802154.Link, B aes.Block] struct {
	node *Node[LinkT, B]
}

// UDP returns the node's UDP service.
func (n *Node[LinkT, B]) UDP() NodeUDP[LinkT, B] { return NodeUDP[LinkT, B]{node: n} }

// SendUDP sends from the node's link-local address for link-local
// destinations (and ff02::1), and from its mesh-local RLOC otherwise.
func (u NodeUDP[LinkT, B]) SendUDP(dst [16]byte, dstPort, srcPort uint16, payload []byte) error {
	short, ext, err := u.node.ResolveMAC(dst)
	if err != nil {
		return err
	}
	d := UDPDatagram{DstIP: dst, SrcPort: srcPort, DstPort: dstPort, Payload: payload, HopLimit: 64}
	if dst[0] == 0xFF || isLinkLocal64(dst) {
		d.SrcIP = u.node.LinkLocalIPv6()
		if dst[0] == 0xFF {
			d.HopLimit = 255
		}
	} else {
		d.SrcIP = u.node.MeshLocalRLOCIPv6()
	}
	if dst == realmLocalAllNodes {
		d.SrcIP = u.node.MeshLocalRLOCIPv6()
	}
	return u.node.SendUDP(d, short, ext)
}

// ReceiveUDP returns the next UDP datagram the node receives.
func (u NodeUDP[LinkT, B]) ReceiveUDP(dst []byte, timeout time.Duration) (UDPIndication, int, error) {
	d, err := u.node.ReceiveUDP(timeout)
	if err != nil {
		return UDPIndication{}, 0, err
	}
	ind := UDPIndication{Src: d.SrcIP, Dst: d.DstIP, SrcPort: d.SrcPort, DstPort: d.DstPort, HopLimit: d.HopLimit}
	if len(d.Payload) > len(dst) {
		return ind, 0, ErrShortBuffer
	}
	return ind, copy(dst, d.Payload), nil
}
