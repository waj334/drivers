package wifi

import (
	"encoding/binary"
	"time"
)

const (
	etherTypeBrcm = 0x886C

	// Offsets within bcm_event_t (Ethernet header + BRCM header + event message).
	evtEtherTypeOffset = 12
	evtOuiOffset       = 19
	evtMsgOffset       = 24
	evtFlagsOffset     = evtMsgOffset + 2
	evtTypeOffset      = evtMsgOffset + 4
	evtStatusOffset    = evtMsgOffset + 8
	evtReasonOffset    = evtMsgOffset + 12
	evtAuthOffset      = evtMsgOffset + 16
	evtDataLenOffset   = evtMsgOffset + 20
	evtAddrOffset      = evtMsgOffset + 24
	evtIfNameOffset    = evtMsgOffset + 30
	evtIfIdxOffset     = evtMsgOffset + 46
	evtBssIdxOffset    = evtMsgOffset + 47
	evtHeaderLength    = evtMsgOffset + 48

	// Event message flags.
	EventFlagLinkUp = 0x01
)

func (c *Cyw4343w[HostT, CacheT]) processAsync(handle BufferHandle) error {
	data := handle.Data

	if len(data) < bcdHeaderLength {
		handle.Close()
		return nil
	}

	eventOffset := bcdHeaderLength + int(data[3])*4
	if eventOffset+evtHeaderLength > len(data) {
		handle.Close()
		return nil
	}

	evt := data[eventOffset:]
	if binary.BigEndian.Uint16(evt[evtEtherTypeOffset:]) != etherTypeBrcm ||
		evt[evtOuiOffset] != 0x00 || evt[evtOuiOffset+1] != 0x10 || evt[evtOuiOffset+2] != 0x18 {
		handle.Close()
		return nil
	}

	ev := AsyncEvent{
		Type:          binary.BigEndian.Uint32(evt[evtTypeOffset:]),
		Status:        binary.BigEndian.Uint32(evt[evtStatusOffset:]),
		Reason:        binary.BigEndian.Uint32(evt[evtReasonOffset:]),
		Auth:          binary.BigEndian.Uint32(evt[evtAuthOffset:]),
		Flags:         binary.BigEndian.Uint16(evt[evtFlagsOffset:]),
		IfIdx:         evt[evtIfIdxOffset],
		BssIdx:        evt[evtBssIdxOffset],
		Data:          data,
		EventOffset:   eventOffset,
		PayloadOffset: eventOffset + evtHeaderLength,
		Handle:        handle,
	}
	for i := 0; i < 6; i++ {
		ev.Addr[i] = evt[evtAddrOffset+i]
	}
	dataLength := binary.BigEndian.Uint32(evt[evtDataLenOffset:])

	if uint64(ev.PayloadOffset)+uint64(dataLength) > uint64(len(data)) {
		handle.Close()
		return nil
	}
	ev.PayloadLength = int(dataLength)

	// Status and reason values of these events overlap other enumerations, so
	// they are shifted into their own ranges (matches WHD).
	switch ev.Type {
	case wlcEPskSup:
		ev.Status += wlcSupStatusOffset
		ev.Reason += wlcESupReasonOffset
	case wlcEPrune:
		ev.Reason += wlcEPruneReasonOffset
	case wlcEDisassoc, wlcEDeauth:
		ev.Status += wlcDot11ScStatusOffset
		ev.Reason += wlcEDot11RcReasonOffset
	}

	if c.debug {
		debugLogEvent(ev.Type, ev.Status, ev.Reason, ev.Flags, ev.BssIdx)
	}

	// Internal state tracking first; it only reads the event.
	c.handleEvent(ev)

	if !c.events.Dispatch(ev) {
		handle.Close()
	}

	return nil
}

// enableEvents adds events to the firmware event mask of bsscfg bss. Events
// are only ever added: unwatched events are simply released on arrival.
func (c *Cyw4343w[HostT, CacheT]) enableEvents(bss uint32, events ...uint32) error {
	if bss >= maxInterface {
		return ErrBadArgument
	}

	c.eventMaskMutex.Lock()
	changed := !c.eventMaskSent[bss]
	mask := &c.eventMask[bss]
	for _, e := range events {
		if e >= eventMaskLength*8 {
			continue
		}
		bit := byte(1) << (e % 8)
		if mask[e/8]&bit == 0 {
			mask[e/8] |= bit
			changed = true
		}
	}
	snapshot := *mask
	c.eventMaskMutex.Unlock()

	if !changed {
		return nil
	}

	return c.sendEventMask(bss, snapshot)
}

func (c *Cyw4343w[HostT, CacheT]) enableEvent(bss uint32, e uint32) error {
	if bss >= maxInterface {
		return ErrBadArgument
	}

	c.eventMaskMutex.Lock()
	changed := !c.eventMaskSent[bss]
	mask := &c.eventMask[bss]
	if e < eventMaskLength*8 {
		bit := byte(1) << (e % 8)
		if mask[e/8]&bit == 0 {
			mask[e/8] |= bit
			changed = true
		}
	}
	snapshot := *mask
	c.eventMaskMutex.Unlock()

	if !changed {
		return nil
	}

	return c.sendEventMask(bss, snapshot)
}

func (c *Cyw4343w[HostT, CacheT]) sendEventMask(bss uint32, snapshot [eventMaskLength]byte) error {
	p, req, err := c.beginBsscfgIovar(bss, IovarStrEventMsgs, eventMaskLength)
	if err != nil {
		return err
	}
	for i := 0; i < eventMaskLength; i++ {
		p[i] = snapshot[i]
	}
	if err = c.execControlClose(req); err != nil {
		return err
	}

	c.eventMaskMutex.Lock()
	c.eventMaskSent[bss] = true
	c.eventMaskMutex.Unlock()
	return nil
}

// Watch subscribes to firmware events of the given types on the primary
// interface and enables them in the firmware event mask. Every event popped
// from the returned waiter must be closed. Call Unwatch when done.
func (c *Cyw4343w[HostT, CacheT]) Watch(events ...uint32) (*Waiter[AsyncEvent], error) {
	return c.watch(staInterface, events...)
}

func (c *Cyw4343w[HostT, CacheT]) watch(bss uint32, events ...uint32) (*Waiter[AsyncEvent], error) {
	w := c.events.Watch(events...)
	if w == nil {
		return nil, ErrWatcherExhausted
	}
	if err := c.enableEvents(bss, events...); err != nil {
		c.events.Unwatch(w)
		return nil, err
	}
	return w, nil
}

func (c *Cyw4343w[HostT, CacheT]) watchOne(bss uint32, event uint32) (*Waiter[AsyncEvent], error) {
	w := c.events.WatchOne(event)
	if w == nil {
		return nil, ErrWatcherExhausted
	}
	if err := c.enableEvent(bss, event); err != nil {
		c.events.Unwatch(w)
		return nil, err
	}
	return w, nil
}

// Unwatch removes a waiter created by Watch and releases queued events.
func (c *Cyw4343w[HostT, CacheT]) Unwatch(w *Waiter[AsyncEvent]) {
	c.events.Unwatch(w)
}

// NextEvent waits for the next event on w, servicing the bus while waiting.
// ok is false if the deadline passes first. A zero deadline waits forever.
func (c *Cyw4343w[HostT, CacheT]) NextEvent(w *Waiter[AsyncEvent], deadline time.Time) (AsyncEvent, bool) {
	return c.NextEventUntil(w, deadline, nil)
}
