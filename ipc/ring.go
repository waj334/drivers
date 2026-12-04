package ipc

import (
	"errors"
	"sync/atomic"
)

const (
	// RingMagic marks an initialized shared-memory SPSC ring header.
	RingMagic uint32 = 0x5349474F // "SIGO"
)

var (
	ErrInvalidCapacity = errors.New("ipc: capacity must be a non-zero power of two")
	ErrClosed          = errors.New("ipc: channel closed")
)

// SharedHeader is laid out across three 32-byte cache lines so WriteIdx
// (producer-owned) and ReadIdx (consumer-owned) never share a cache line on
// Cortex-M7 or Cortex-M33 cores.
type SharedHeader struct {
	Magic    uint32
	Capacity uint32
	Flags    uint32
	_pad0    [5]uint32

	WriteIdx uint32
	_pad1    [7]uint32

	ReadIdx uint32
	_pad2   [7]uint32
}

// SharedRing16 is a self-contained 16-slot shared-memory ring suitable for
// placement in a NOLOAD .ipc_shared linker section via //sigo:section .ipc_shared.
type SharedRing16[T any] struct {
	Header SharedHeader
	Slots  [16]T
}

// SharedRing64 is a self-contained 64-slot shared-memory ring suitable for
// placement in a NOLOAD .ipc_shared linker section via //sigo:section .ipc_shared.
type SharedRing64[T any] struct {
	Header SharedHeader
	Slots  [64]T
}

// SharedRing256 is a self-contained 256-slot shared-memory ring suitable for
// placement in a NOLOAD .ipc_shared linker section via //sigo:section .ipc_shared.
type SharedRing256[T any] struct {
	Header SharedHeader
	Slots  [256]T
}

// Ring is a lock-free, zero-allocation Single-Producer Single-Consumer (SPSC)
// typed ring buffer backed by shared SRAM.
type Ring[T any] struct {
	hdr   *SharedHeader
	slots []T
	mask  uint32
}

func isPowerOfTwo(n uint32) bool {
	return n > 0 && (n&(n-1)) == 0
}

// InitProducer initializes hdr and slots as a fresh SPSC ring and publishes
// RingMagic with release semantics so a remote consumer can attach safely.
func (r *Ring[T]) InitProducer(hdr *SharedHeader, slots []T) error {
	capU32 := uint32(len(slots))
	if hdr == nil || !isPowerOfTwo(capU32) {
		return ErrInvalidCapacity
	}
	atomic.StoreUint32(&hdr.Magic, 0)
	atomic.StoreUint32(&hdr.Capacity, capU32)
	atomic.StoreUint32(&hdr.Flags, 0)
	atomic.StoreUint32(&hdr.WriteIdx, 0)
	atomic.StoreUint32(&hdr.ReadIdx, 0)
	atomic.StoreUint32(&hdr.Magic, RingMagic)

	r.hdr = hdr
	r.slots = slots
	r.mask = capU32 - 1
	return nil
}

// Attach attaches to an already-initialized shared ring once the producer has
// published RingMagic. Returns true if ready, or false if not yet initialized.
func (r *Ring[T]) Attach(hdr *SharedHeader, slots []T) bool {
	capU32 := uint32(len(slots))
	if hdr == nil || !isPowerOfTwo(capU32) {
		return false
	}
	if atomic.LoadUint32(&hdr.Magic) != RingMagic {
		return false
	}
	if atomic.LoadUint32(&hdr.Capacity) != capU32 {
		return false
	}
	r.hdr = hdr
	r.slots = slots
	r.mask = capU32 - 1
	return true
}

// Ready reports whether the shared ring header carries a valid RingMagic marker.
func (r *Ring[T]) Ready() bool {
	return r.hdr != nil && atomic.LoadUint32(&r.hdr.Magic) == RingMagic
}

// Len returns the approximate number of unread items currently in the ring.
func (r *Ring[T]) Len() int {
	if r.hdr == nil {
		return 0
	}
	w := atomic.LoadUint32(&r.hdr.WriteIdx)
	rd := atomic.LoadUint32(&r.hdr.ReadIdx)
	return int(w - rd)
}

// Cap returns the slot capacity of the ring.
func (r *Ring[T]) Cap() int {
	return len(r.slots)
}

// TryPush writes v into the next available slot without blocking.
// Returns false if the ring is full.
func (r *Ring[T]) TryPush(v T) bool {
	w := atomic.LoadUint32(&r.hdr.WriteIdx)
	rd := atomic.LoadUint32(&r.hdr.ReadIdx)
	if w-rd >= uint32(len(r.slots)) {
		return false
	}
	r.slots[w&r.mask] = v
	atomic.StoreUint32(&r.hdr.WriteIdx, w+1)
	return true
}

// TryPop reads and consumes the oldest item from the ring without blocking.
// Returns (zero, false) if the ring is empty.
func (r *Ring[T]) TryPop() (T, bool) {
	var zero T
	rd := atomic.LoadUint32(&r.hdr.ReadIdx)
	w := atomic.LoadUint32(&r.hdr.WriteIdx)
	if rd == w {
		return zero, false
	}
	val := r.slots[rd&r.mask]
	atomic.StoreUint32(&r.hdr.ReadIdx, rd+1)
	return val, true
}
