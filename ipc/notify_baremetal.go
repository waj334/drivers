//go:build baremetal

package ipc

import (
	"context"
	"event"
	"time"
)

// cancelPoll bounds how long a wait with a cancelable context sleeps before
// re-checking it: an Event cannot be woken by ctx.Done, so cancellation
// without a deadline is noticed within this interval.
const cancelPoll = 10 * time.Millisecond

// channelNotify parks the waiting goroutine until the doorbell ISR signals.
type channelNotify struct {
	ev event.Event
}

func (n *channelNotify) init() {}

// signal is ISR-safe and does not allocate.
func (n *channelNotify) signal() { n.ev.Signal() }

// clearBeforeCheck drops stale wakeups before the caller checks the ring; a
// signal that arrives after it makes the following wait return at once.
func (n *channelNotify) clearBeforeCheck() { n.ev.Clear() }

// wait parks until signalled. With a cancelable context it wakes at least
// every cancelPoll (or at the deadline, if sooner) and returns nil, so the
// caller re-checks the ring and calls wait again, which reports ctx.Err.
func (n *channelNotify) wait(ctx context.Context) error {
	if ctx == nil || ctx.Done() == nil {
		n.ev.Wait()
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d := cancelPoll
	if dl, ok := ctx.Deadline(); ok {
		if until := time.Until(dl); until < d {
			d = until
		}
	}
	if d <= 0 {
		// The deadline has passed; ctx.Err may lag until its timer runs.
		return context.DeadlineExceeded
	}
	n.ev.WaitTimeout(d)
	return nil
}
