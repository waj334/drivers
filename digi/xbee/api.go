package xbee

import (
	"sync"
	"time"
)

// API frame identifiers used by the API layer.
const (
	FrameModemStatus      = 0x8A
	FrameTransmitStatus   = 0x8B // Zigbee and Thread extended transmit status
	FrameTxStatus154      = 0x89 // 802.15.4 transmit status
	FrameExplicitRequest  = 0x11
	FrameExplicitRxInd    = 0x91
	FrameTransmitRequest  = 0x10
	FrameRxPacket         = 0x90
	FrameRx64Indicator    = 0x80
	FrameRx16Indicator    = 0x81
	ModemStatusHWReset    = 0x00
	ModemStatusWatchdog   = 0x01
	DeliveryStatusSuccess = 0x00
)

// TxStatus is a transmit status frame matched to a request.
type TxStatus struct {
	FrameID   uint8
	Dst16     uint16 // 0x8B only: the destination's (discovered) short address
	Retries   uint8  // 0x8B only
	Delivery  uint8  // DeliveryStatusSuccess or a failure code
	Discovery uint8  // 0x8B only
}

// indicationQueueLen bounds received indications held between Receive calls.
const indicationQueueLen = 4

// retiredIDs remembers frame IDs whose status never arrived, so they are
// not reused until retireFor has passed.
const (
	retiredIDs = 8
	retireFor  = 10 * time.Second
)

// API is the XBee API layer over a FrameTransport. It assigns frame IDs,
// matches transmit status frames to requests, queues indications in
// bounded storage and handles modem status frames.
//
// There is no background goroutine: Request and Receive run the receive
// pump themselves, one caller at a time.
type API[T FrameTransport] struct {
	transport T
	mu        sync.Mutex
	nextID    uint8

	retired [retiredIDs]struct {
		id    uint8
		until time.Time
	}

	queue [indicationQueueLen]struct {
		n    int
		data [MaxFrameData]byte
	}
	head, count int
	overflow    bool

	resetSeen bool
	// ModemStatus is the last modem status received, and Resets counts
	// hardware and watchdog resets.
	ModemStatus uint8
	Resets      uint32

	rx [MaxFrameData]byte
}

// NewAPI returns the API layer over transport.
func NewAPI[T FrameTransport](transport T) *API[T] {
	return &API[T]{transport: transport}
}

// Transport returns the underlying transport.
func (a *API[T]) Transport() T { return a.transport }

func (a *API[T]) idRetired(id uint8, now time.Time) bool {
	for i := range a.retired {
		if a.retired[i].id == id && now.Before(a.retired[i].until) {
			return true
		}
	}
	return false
}

func (a *API[T]) retire(id uint8, now time.Time) {
	oldest := 0
	for i := range a.retired {
		if a.retired[i].id == 0 || !now.Before(a.retired[i].until) {
			oldest = i
			break
		}
		if a.retired[i].until.Before(a.retired[oldest].until) {
			oldest = i
		}
	}
	a.retired[oldest].id, a.retired[oldest].until = id, now.Add(retireFor)
}

func (a *API[T]) allocID(now time.Time) (uint8, error) {
	for i := 0; i < 255; i++ {
		a.nextID++
		if a.nextID == 0 {
			a.nextID = 1
		}
		if !a.idRetired(a.nextID, now) {
			return a.nextID, nil
		}
	}
	return 0, ErrNoFrameID
}

// dispatch handles one received frame. It returns a status frame's fields
// when f is a transmit status.
func (a *API[T]) dispatch(f []byte) (st TxStatus, isStatus bool) {
	switch f[0] {
	case FrameModemStatus:
		if len(f) >= 2 {
			a.ModemStatus = f[1]
			if f[1] == ModemStatusHWReset || f[1] == ModemStatusWatchdog {
				a.Resets++
				a.resetSeen = true
			}
		}
	case FrameTransmitStatus:
		if len(f) >= 7 {
			return TxStatus{FrameID: f[1], Dst16: uint16(f[2])<<8 | uint16(f[3]), Retries: f[4], Delivery: f[5], Discovery: f[6]}, true
		}
	case FrameTxStatus154:
		if len(f) >= 3 {
			return TxStatus{FrameID: f[1], Delivery: f[2]}, true
		}
	default:
		if a.count == indicationQueueLen {
			a.overflow = true
			return
		}
		slot := &a.queue[(a.head+a.count)%indicationQueueLen]
		slot.n = copy(slot.data[:], f)
		a.count++
	}
	return
}

// Request sends frame, whose byte 1 is the frame ID slot, and waits until
// deadline for its transmit status. A late status for an earlier,
// timed-out request is discarded. A module reset fails the request with
// ErrModemReset.
func (a *API[T]) Request(frame []byte, deadline time.Time) (TxStatus, error) {
	if len(frame) < 2 {
		return TxStatus{}, ErrShortBuffer
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	id, err := a.allocID(time.Now())
	if err != nil {
		return TxStatus{}, err
	}
	frame[1] = id
	a.resetSeen = false
	if err := a.transport.WriteFrame(frame, deadline); err != nil {
		return TxStatus{}, err
	}
	for {
		n, err := a.transport.ReadFrame(a.rx[:], deadline)
		if err == ErrTimeout {
			a.retire(id, time.Now())
			return TxStatus{}, ErrTimeout
		}
		if err == ErrOverflow {
			a.overflow = true
			continue
		}
		if err != nil {
			return TxStatus{}, err
		}
		if n == 0 {
			continue
		}
		st, ok := a.dispatch(a.rx[:n])
		if a.resetSeen {
			return TxStatus{}, ErrModemReset
		}
		if ok && st.FrameID == id {
			return st, nil
		}
	}
}

// Send writes frame without waiting for a status (frame ID 0).
func (a *API[T]) Send(frame []byte, deadline time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(frame) >= 2 {
		frame[1] = 0
	}
	return a.transport.WriteFrame(frame, deadline)
}

// Receive returns the next indication frame (anything other than modem and
// transmit status), copying its data into dst. ErrOverflow reports, once,
// that indications were dropped because the queue was full.
func (a *API[T]) Receive(dst []byte, deadline time.Time) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for {
		if a.overflow {
			a.overflow = false
			return 0, ErrOverflow
		}
		if a.count > 0 {
			slot := &a.queue[a.head]
			a.head = (a.head + 1) % indicationQueueLen
			a.count--
			if slot.n > len(dst) {
				return 0, ErrShortBuffer
			}
			return copy(dst, slot.data[:slot.n]), nil
		}
		n, err := a.transport.ReadFrame(a.rx[:], deadline)
		if err == ErrOverflow {
			a.overflow = true
			continue
		}
		if err != nil {
			return 0, err
		}
		if n > 0 {
			a.dispatch(a.rx[:n])
		}
	}
}
