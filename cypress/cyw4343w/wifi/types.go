package wifi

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
	release func()
}

func (b BufferHandle) Close() {
	if b.release != nil {
		b.release()
	}
}
