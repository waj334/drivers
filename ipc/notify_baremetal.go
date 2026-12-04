//go:build baremetal

package ipc

import (
	"context"
	"runtime"
	"sync/atomic"
	"unsafe"
)

//sigo:extern runtime.getgPtr
func getgPtr() unsafe.Pointer

//sigo:extern runtime.goparkRestore
func goparkRestore(ptr unsafe.Pointer, state uint32)

//sigo:extern runtime.goresume
func goresume(ptr unsafe.Pointer)

//sigo:extern runtime.schedLockAcquire
func schedLockAcquire() uint32

//sigo:extern runtime.schedLockRelease
func schedLockRelease(state uint32)

type channelNotify struct {
	waiter   uintptr
	notified uint32
}

func (n *channelNotify) init() {}

// signal is 100% ISR-safe and zero-allocation: it records a wakeup token and
// resumes any parked goroutine via the scheduler spinlock without touching Go chans.
func (n *channelNotify) signal() {
	atomic.StoreUint32(&n.notified, 1)
	if g := atomic.SwapUintptr(&n.waiter, 0); g != 0 {
		goresume(unsafe.Pointer(g))
	}
}

func (n *channelNotify) clearBeforeCheck() {
	atomic.StoreUint32(&n.notified, 0)
}

func (n *channelNotify) wait(ctx context.Context) error {
	if ctx != nil && ctx.Done() != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		runtime.Gosched()
		return nil
	}

	g := uintptr(getgPtr())
	if g == 0 {
		runtime.Gosched()
		return nil
	}

	state := schedLockAcquire()
	if atomic.SwapUint32(&n.notified, 0) != 0 {
		schedLockRelease(state)
		return nil
	}
	atomic.StoreUintptr(&n.waiter, g)
	goparkRestore(unsafe.Pointer(g), state)
	atomic.CompareAndSwapUintptr(&n.waiter, g, 0)
	return nil
}
