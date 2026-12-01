package wifi

import "unsafe"

const msgIfaceNameMax = 16

type macType [6]byte

type bcdHeaderType struct {
	flags      byte
	priority   byte
	flags2     byte
	dataOffset byte
}

const (
	bcdHeaderLength = 4
	bdcFlag2IfMask  = 0x0F
)

// BufferHandle is a view into a pooled DMA buffer. Close returns the underlying
// buffer to the pool it came from. A zero BufferHandle is valid and Close is a
// no-op on it.
type BufferHandle struct {
	Data    []byte
	release func(owner, slot unsafe.Pointer, gen uint32)
	owner   unsafe.Pointer
	slot    unsafe.Pointer
	gen     uint32
}

func (b BufferHandle) Close() {
	if b.release != nil {
		b.release(b.owner, b.slot, b.gen)
	}
}

func (b BufferHandle) subslice(start, end int) BufferHandle {
	b.Data = b.Data[start:end]
	return b
}
