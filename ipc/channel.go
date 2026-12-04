package ipc

import (
	"context"
	"runtime"
	"sync/atomic"
	"unsafe"
)

// Doorbell matches pkg.si-go.dev/chip/core/hal/ipc.Doorbell structurally so any
// platform doorbell implementation plugs into Channel[T] with zero adapters.
type Doorbell interface {
	Notify()
	SetHandler(fn func(ctx unsafe.Pointer), ctx unsafe.Pointer)
}

const flagClosed uint32 = 1 << 0

// Channel wraps a shared-memory SPSC Ring[T] and an optional cross-core
// Doorbell so blocking Send and Recv park the calling goroutine until woken by
// the Doorbell ISR (without heap allocations per transfer).
type Channel[T any] struct {
	ring   Ring[T]
	bell   Doorbell
	notify channelNotify
}

func onChannelDoorbell[T any](ctx unsafe.Pointer) {
	ch := (*Channel[T])(ctx)
	ch.notify.signal()
}

// InitProducer initializes c in-place as the producer end of a shared SPSC channel
// and rings bell (if non-nil) to wake a consumer waiting in AttachConsumer.
func (c *Channel[T]) InitProducer(hdr *SharedHeader, slots []T, bell Doorbell) error {
	if err := c.ring.InitProducer(hdr, slots); err != nil {
		return err
	}
	c.bell = bell
	c.notify.init()
	if bell != nil {
		bell.SetHandler(onChannelDoorbell[T], unsafe.Pointer(c))
		bell.Notify()
	}
	return nil
}

// AttachConsumer initializes c in-place as the consumer end of a shared SPSC
// channel, waiting until the remote producer publishes RingMagic.
func (c *Channel[T]) AttachConsumer(hdr *SharedHeader, slots []T, bell Doorbell) error {
	c.notify.init()
	c.bell = bell
	if bell != nil {
		bell.SetHandler(onChannelDoorbell[T], unsafe.Pointer(c))
	}
	for {
		c.notify.clearBeforeCheck()
		if c.ring.Attach(hdr, slots) {
			return nil
		}
		if c.bell != nil {
			_ = c.notify.wait(context.Background())
		} else {
			runtime.Gosched()
		}
	}
}

// Close marks the shared ring closed and notifies the remote endpoint.
func (c *Channel[T]) Close() {
	if c.ring.hdr == nil {
		return
	}
	for {
		old := atomic.LoadUint32(&c.ring.hdr.Flags)
		if atomic.CompareAndSwapUint32(&c.ring.hdr.Flags, old, old|flagClosed) {
			break
		}
	}
	if c.bell != nil {
		c.bell.Notify()
	}
	c.notify.signal()
}

func (c *Channel[T]) isClosed() bool {
	return c.ring.hdr != nil && (atomic.LoadUint32(&c.ring.hdr.Flags)&flagClosed) != 0
}

// TrySend attempts a non-blocking send and rings the remote Doorbell on success.
func (c *Channel[T]) TrySend(v T) bool {
	if c.isClosed() {
		return false
	}
	if !c.ring.TryPush(v) {
		return false
	}
	if c.bell != nil {
		c.bell.Notify()
	}
	return true
}

// TryRecv attempts a non-blocking receive and rings the remote Doorbell on
// success (waking a producer that may be waiting for free space).
func (c *Channel[T]) TryRecv() (T, bool) {
	v, ok := c.ring.TryPop()
	if ok && c.bell != nil {
		c.bell.Notify()
	}
	return v, ok
}

// Send blocks until v is written to the shared ring, the channel is closed, or
// ctx is canceled.
func (c *Channel[T]) Send(ctx context.Context, v T) error {
	for {
		c.notify.clearBeforeCheck()
		if c.isClosed() {
			return ErrClosed
		}
		if c.TrySend(v) {
			return nil
		}
		if c.bell != nil {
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
func (c *Channel[T]) Recv(ctx context.Context) (T, error) {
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
		if c.bell != nil {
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
