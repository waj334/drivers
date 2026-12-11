package mesh

import (
	"errors"
	"sync"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// Errors of the access contract.
var (
	ErrUnsupported   = errors.New("mesh: not supported by this backend")
	ErrShortBuffer   = errors.New("mesh: receive buffer too small")
	ErrTimeout       = errors.New("mesh: receive timeout")
	ErrQueueOverflow = errors.New("mesh: access message queue overflow")
)

// DefaultTTLValue in AccessTx.TTL selects the node's default TTL.
const DefaultTTLValue = 0xFF

// AccessTx is one access-layer message to send.
type AccessTx struct {
	AppKeyIndex int
	UseDevKey   bool   // encrypt with the device key instead of an app key
	Dst         uint16 // unicast or group address
	// Virtual selects the virtual address at VirtualIndex instead of Dst.
	Virtual      bool
	VirtualIndex int
	TTL          uint8 // DefaultTTLValue for the default
	Opcode       uint32
	Params       []byte
	// ForceSegmented and LargeMIC are hints; a backend may segment or
	// choose the MIC size itself.
	ForceSegmented bool
	LargeMIC       bool
}

// AccessRx describes one received access-layer message.
type AccessRx struct {
	Src, Dst    uint16
	TTL         uint8
	AppKeyIndex int
	UseDevKey   bool
	Opcode      uint32
	HasRSSI     bool
	RSSI        int8
}

// Access is the Bluetooth Mesh access-layer contract. It is implemented by
// the host node (NodeAccess) and by mesh co-processors (Nordic mesh serial;
// Silicon Labs for vendor opcodes only).
type Access interface {
	// SendAccess sends tx and returns when the backend transmitted it.
	SendAccess(tx *AccessTx) error
	// ReceiveAccess waits up to timeout for a message, copies its
	// parameters into dst and returns their length.
	ReceiveAccess(dst []byte, timeout time.Duration) (AccessRx, int, error)
}

// accessQueueLen bounds the messages NodeAccess holds between receives.
const accessQueueLen = 4

type queuedAccess struct {
	rx     AccessRx
	n      int
	params [MaxSegAccessLen]byte
}

// NodeAccess implements Access on a host Node. It installs the node's
// access handler; do not call SetAccessHandler while it is in use.
// Received messages wait in a bounded queue; when it is full, new messages
// are dropped and the next ReceiveAccess returns ErrQueueOverflow once.
type NodeAccess[BearerT Bearer, B aes.Block] struct {
	node     *Node[BearerT, B]
	queue    chan *queuedAccess
	free     chan *queuedAccess
	mu       sync.Mutex
	overflow bool
	slots    [accessQueueLen]queuedAccess
}

var _ Access = (*NodeAccess[NoopBearer, aes.Software])(nil)

// NewNodeAccess returns the access service of node.
func NewNodeAccess[BearerT Bearer, B aes.Block](node *Node[BearerT, B]) *NodeAccess[BearerT, B] {
	a := &NodeAccess[BearerT, B]{
		node:  node,
		queue: make(chan *queuedAccess, accessQueueLen),
		free:  make(chan *queuedAccess, accessQueueLen),
	}
	for i := range a.slots {
		a.free <- &a.slots[i]
	}
	node.SetAccessHandler(a.deliver)
	return a
}

func (a *NodeAccess[BearerT, B]) deliver(msg AccessMessage) {
	select {
	case q := <-a.free:
		q.rx = AccessRx{Src: msg.Src, Dst: msg.Dst, TTL: msg.TTL, AppKeyIndex: msg.AppIdx, UseDevKey: msg.UsedDev, Opcode: msg.Opcode}
		q.n = copy(q.params[:], msg.Params)
		a.queue <- q
	default:
		a.mu.Lock()
		a.overflow = true
		a.mu.Unlock()
	}
}

// SendAccess packs and transmits tx. Virtual destinations are not
// supported by the host node.
func (a *NodeAccess[BearerT, B]) SendAccess(tx *AccessTx) error {
	if tx.Virtual {
		return ErrUnsupported
	}
	return a.node.sendAccess(tx.AppKeyIndex, tx.UseDevKey, tx.Dst, tx.TTL, tx.Opcode, tx.Params)
}

// ReceiveAccess returns the next queued message.
func (a *NodeAccess[BearerT, B]) ReceiveAccess(dst []byte, timeout time.Duration) (AccessRx, int, error) {
	a.mu.Lock()
	if a.overflow {
		a.overflow = false
		a.mu.Unlock()
		return AccessRx{}, 0, ErrQueueOverflow
	}
	a.mu.Unlock()
	var q *queuedAccess
	select {
	case q = <-a.queue:
	case <-time.After(timeout):
		return AccessRx{}, 0, ErrTimeout
	}
	rx, n := q.rx, q.n
	if n > len(dst) {
		a.free <- q
		return rx, 0, ErrShortBuffer
	}
	copy(dst, q.params[:n])
	a.free <- q
	return rx, n, nil
}

// GenericOnOffClient is the typed Generic OnOff client model contract.
// GenericOnOff implements it over any Access; a backend with native typed
// clients may implement it directly.
type GenericOnOffClient interface {
	// SetOnOff sends Generic OnOff Set (acked) or Set Unacknowledged.
	// transition, when non-nil, is the Transition Time and Delay pair.
	SetOnOff(dst uint16, on bool, tid uint8, transition *Transition, acked bool) error
}

// Transition carries the optional Generic OnOff Set transition fields.
type Transition struct {
	Time  uint8 // Generic Default Transition Time encoding
	Delay uint8 // in 5 ms steps
}

// GenericOnOff implements GenericOnOffClient over an Access backend with
// the given app key.
type GenericOnOff[A Access] struct {
	access      A
	appKeyIndex int
}

var _ GenericOnOffClient = (*GenericOnOff[*NodeAccess[NoopBearer, aes.Software]])(nil)

// NewGenericOnOff returns a Generic OnOff client that sends through access
// with the app key at appKeyIndex.
func NewGenericOnOff[A Access](access A, appKeyIndex int) *GenericOnOff[A] {
	return &GenericOnOff[A]{access: access, appKeyIndex: appKeyIndex}
}

// SetOnOff sends opcode 0x8202 (acked) or 0x8203 with OnOff, TID and the
// optional transition.
func (g *GenericOnOff[A]) SetOnOff(dst uint16, on bool, tid uint8, transition *Transition, acked bool) error {
	var p [4]byte
	if on {
		p[0] = 1
	}
	p[1] = tid
	n := 2
	if transition != nil {
		p[2], p[3] = transition.Time, transition.Delay
		n = 4
	}
	op := OpcodeGenericOnOffSetUnack
	if acked {
		op = OpcodeGenericOnOffSet
	}
	return g.access.SendAccess(&AccessTx{AppKeyIndex: g.appKeyIndex, Dst: dst, TTL: DefaultTTLValue, Opcode: op, Params: p[:n]})
}
