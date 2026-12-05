package ipc

import (
	"context"
	"runtime"
	"sync/atomic"
	"unsafe"
)

// Doorbell is the type constraint for Channel's doorbell. It matches
// pkg.si-go.dev/chip/core/hal/ipc.Doorbell structurally, so any platform
// doorbell (for example *cm7.Doorbell) plugs in with no adapter. Channel
// holds the concrete type and calls it directly, not through an interface.
//
// The zero value of the type means "no doorbell": a nil pointer, or
// NoDoorbell{}. Blocking Send and Recv then yield and poll instead of parking.
type Doorbell interface {
	comparable
	Notify()
	SetHandler(fn func(ctx unsafe.Pointer), ctx unsafe.Pointer)
}

// NoDoorbell is a Doorbell for channels without one, such as two goroutines
// on the same core: Channel[T, NoDoorbell].
type NoDoorbell struct{}

func (NoDoorbell) Notify()                                             {}
func (NoDoorbell) SetHandler(func(ctx unsafe.Pointer), unsafe.Pointer) {}

const flagClosed uint32 = 1 << 0

// Channel wraps a shared-memory SPSC Ring[T] and an optional cross-core
// Doorbell so blocking Send and Recv park the calling goroutine until woken by
// the Doorbell ISR (without heap allocations per transfer).
type Channel[T any, B Doorbell] struct {
	ring    Ring[T]
	bell    B
	hasBell bool // bell is not the zero value of B
	notify  channelNotify
}

func onChannelDoorbell[T any, B Doorbell](ctx unsafe.Pointer) {
	ch := (*Channel[T, B])(ctx)
	ch.notify.signal()
}

// setBell records bell and reports whether it is a real doorbell.
func (c *Channel[T, B]) setBell(bell B) bool {
	var none B
	c.bell = bell
	c.hasBell = bell != none
	return c.hasBell
}

// InitProducer initializes c in-place as the producer end of a shared SPSC channel
// and rings bell (unless it is the zero value) to wake a consumer waiting in AttachConsumer.
func (c *Channel[T, B]) InitProducer(hdr *SharedHeader, slots []T, bell B) error {
	if err := c.ring.InitProducer(hdr, slots); err != nil {
		return err
	}
	c.notify.init()
	if c.setBell(bell) {
		bell.SetHandler(onChannelDoorbell[T, B], unsafe.Pointer(c))
		bell.Notify()
	}
	return nil
}

// AttachConsumer initializes c in-place as the consumer end of a shared SPSC
// channel, waiting until the remote producer publishes RingMagic.
func (c *Channel[T, B]) AttachConsumer(hdr *SharedHeader, slots []T, bell B) error {
	c.notify.init()
	if c.setBell(bell) {
		bell.SetHandler(onChannelDoorbell[T, B], unsafe.Pointer(c))
	}
	for {
		c.notify.clearBeforeCheck()
		if c.ring.Attach(hdr, slots) {
			return nil
		}
		if c.hasBell {
			_ = c.notify.wait(context.Background())
		} else {
			runtime.Gosched()
		}
	}
}

// Close marks the shared ring closed and notifies the remote endpoint.
func (c *Channel[T, B]) Close() {
	if c.ring.hdr == nil {
		return
	}
	for {
		old := atomic.LoadUint32(&c.ring.hdr.Flags)
		if atomic.CompareAndSwapUint32(&c.ring.hdr.Flags, old, old|flagClosed) {
			break
		}
	}
	if c.hasBell {
		c.bell.Notify()
	}
	c.notify.signal()
}

func (c *Channel[T, B]) isClosed() bool {
	return c.ring.hdr != nil && (atomic.LoadUint32(&c.ring.hdr.Flags)&flagClosed) != 0
}

// TrySend attempts a non-blocking send and rings the remote Doorbell on success.
func (c *Channel[T, B]) TrySend(v T) bool {
	if c.isClosed() {
		return false
	}
	if !c.ring.TryPush(v) {
		return false
	}
	if c.hasBell {
		c.bell.Notify()
	}
	return true
}

// TryRecv attempts a non-blocking receive and rings the remote Doorbell on
// success (waking a producer that may be waiting for free space).
func (c *Channel[T, B]) TryRecv() (T, bool) {
	v, ok := c.ring.TryPop()
	if ok && c.hasBell {
		c.bell.Notify()
	}
	return v, ok
}

// Send blocks until v is written to the shared ring, the channel is closed, or
// ctx is canceled.
func (c *Channel[T, B]) Send(ctx context.Context, v T) error {
	for {
		c.notify.clearBeforeCheck()
		if c.isClosed() {
			return ErrClosed
		}
		if c.TrySend(v) {
			return nil
		}
		if c.hasBell {
			if err := c.notify.wait(ctx); err != nil {
				return err
			}
		} else {
			if ctx != nil && ctx.Done() != nil {
				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
				}
			}
			runtime.Gosched()
		}
	}
}

// Recv blocks until a value is read from the shared ring, the channel is closed
// and drained, or ctx is canceled.
func (c *Channel[T, B]) Recv(ctx context.Context) (T, error) {
	var zero T
	for {
		c.notify.clearBeforeCheck()
		if v, ok := c.TryRecv(); ok {
			return v, nil
		}
		if c.isClosed() {
			if v, ok := c.TryRecv(); ok {
				return v, nil
			}
			return zero, ErrClosed
		}
		if c.hasBell {
			if err := c.notify.wait(ctx); err != nil {
				return zero, err
			}
		} else {
			if ctx != nil && ctx.Done() != nil {
				select {
				case <-ctx.Done():
					return zero, ctx.Err()
				default:
				}
			}
			runtime.Gosched()
		}
	}
}
