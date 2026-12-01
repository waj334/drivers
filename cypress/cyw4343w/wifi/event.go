package wifi

import "sync"

const (
	maxPendingEvents = 8
	maxEventWaiters  = 8
)

type Event interface {
	Close()
	TypeId() uint32
}

// AsyncEvent is an asynchronous event delivered by the WLAN firmware.
type AsyncEvent struct {
	Type   uint32 // WLC_E_* event number.
	Status uint32 // WLC_E_STATUS_* (shifted for PSK_SUP/DEAUTH/DISASSOC).
	Reason uint32 // Event specific reason code (shifted like Status).
	Auth   uint32 // Authentication type.
	Flags  uint16 // WLC_EVENT_MSG_* flags (EventFlagLinkUp, ...).
	Addr   [6]byte
	IfIdx  uint8 // Firmware interface index.
	BssIdx uint8 // bsscfg index the event refers to.

	Data          []byte
	EventOffset   int
	PayloadOffset int
	PayloadLength int
	Handle        BufferHandle
}

func (event AsyncEvent) Close() {
	event.Handle.Close()
}

func (event AsyncEvent) TypeId() uint32 {
	return event.Type
}

// Payload returns the event specific data following the event header.
func (event AsyncEvent) Payload() []byte {
	return event.Data[event.PayloadOffset : event.PayloadOffset+event.PayloadLength]
}

// LinkUp reports whether the link flag is set (meaningful for EventLink).
func (event AsyncEvent) LinkUp() bool {
	return event.Flags&EventFlagLinkUp != 0
}

type Waiter[EventT Event] struct {
	events [maxPendingEvents]uint32
	count  int

	queue [maxPendingEvents]EventT
	head  int
	tail  int
	size  int

	closed bool
}

func (w *Waiter[EventT]) Match(eventType uint32) bool {
	for i := 0; i < w.count; i++ {
		if w.events[i] == eventType {
			return true
		}
	}
	return false
}

func (w *Waiter[EventT]) Push(event EventT) bool {
	if w.size == len(w.queue) {
		return false
	}

	w.queue[w.tail] = event
	w.tail++
	if w.tail == len(w.queue) {
		w.tail = 0
	}
	w.size++
	return true
}

// Pop removes the oldest queued event. It is not synchronized with Dispatch;
// use Dispatcher.Pop when events may arrive concurrently.
func (w *Waiter[EventT]) Pop() (EventT, bool) {
	var zero EventT
	if w.size == 0 {
		return zero, false
	}

	event := w.queue[w.head]
	w.queue[w.head] = zero

	w.head++
	if w.head == len(w.queue) {
		w.head = 0
	}

	w.size--
	return event, true
}

type Dispatcher[EventT Event] struct {
	mu      sync.Mutex
	waiters [maxEventWaiters]*Waiter[EventT]
	pool    [maxEventWaiters]Waiter[EventT]
	inUse   [maxEventWaiters]bool
}

func (d *Dispatcher[EventT]) Watch(events ...uint32) *Waiter[EventT] {
	d.mu.Lock()
	for i := 0; i < len(d.waiters); i++ {
		if !d.inUse[i] {
			d.inUse[i] = true
			w := &d.pool[i]
			*w = Waiter[EventT]{}
			n := min(len(events), len(w.events))
			for j := 0; j < n; j++ {
				w.events[j] = events[j]
			}
			w.count = n
			d.waiters[i] = w
			d.mu.Unlock()
			return w
		}
	}
	d.mu.Unlock()

	return nil
}

func (d *Dispatcher[EventT]) WatchOne(event uint32) *Waiter[EventT] {
	d.mu.Lock()
	for i := 0; i < len(d.waiters); i++ {
		if !d.inUse[i] {
			d.inUse[i] = true
			w := &d.pool[i]
			*w = Waiter[EventT]{}
			w.events[0] = event
			w.count = 1
			d.waiters[i] = w
			d.mu.Unlock()
			return w
		}
	}
	d.mu.Unlock()

	return nil
}

func (d *Dispatcher[EventT]) Unwatch(w *Waiter[EventT]) {
	if w == nil {
		return
	}

	d.mu.Lock()

	slot := -1
	for i := 0; i < len(d.waiters); i++ {
		if d.waiters[i] == w {
			d.waiters[i] = nil
			slot = i
			break
		}
	}

	w.closed = true

	// Release any events still queued to this waiter.
	for {
		event, ok := w.Pop()
		if !ok {
			break
		}
		event.Close()
	}

	if slot >= 0 {
		d.inUse[slot] = false
	}

	d.mu.Unlock()
}

// Pop removes the oldest event queued to w, synchronized with Dispatch.
func (d *Dispatcher[EventT]) Pop(w *Waiter[EventT]) (EventT, bool) {
	d.mu.Lock()
	event, ok := w.Pop()
	d.mu.Unlock()
	return event, ok
}

// Dispatch hands event to the first waiter watching its type. It returns false
// when nobody took ownership, in which case the caller must close the event.
func (d *Dispatcher[EventT]) Dispatch(event EventT) bool {
	d.mu.Lock()

	for i := 0; i < len(d.waiters); i++ {
		w := d.waiters[i]
		if w == nil || w.closed {
			continue
		}

		if !w.Match(event.TypeId()) {
			continue
		}

		if !w.Push(event) {
			// This waiter is full; try the next one.
			continue
		}

		d.mu.Unlock()
		return true
	}

	d.mu.Unlock()
	return false
}
