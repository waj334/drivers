// Package type2 emulates an NFC Forum Type 2 Tag (NTAG21x-compatible
// four-byte pages) and provides its memory layout (Image) separately, for
// drivers of tag chips that answer Type 2 commands themselves.
package type2

import (
	"sync/atomic"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

// MemorySize is the memory of an emulated Tag: 256 blocks of 4 bytes.
const MemorySize = 1024

// Type 2 Tag commands and four-bit ACK/NAK replies.
const (
	cmdRead         byte = 0x30
	cmdWrite        byte = 0xA2
	cmdSectorSelect byte = 0xC2
	cmdHalt         byte = 0x50
	ack             byte = 0x0A
	nakWriteProtect byte = 0x00
	nakInvalidArg   byte = 0x01
)

// Tag emulates an NFC Forum Type 2 Tag in a MemorySize Image.
// HandleCommand is allocation-free and safe to call from an interrupt handler.
type Tag struct {
	mem      [MemorySize]byte
	writable bool
	reads    atomic.Uint32
	writes   atomic.Uint32
}

var _ ndef.Publisher = (*Tag)(nil)

// Image returns the tag's memory.
func (t *Tag) Image() Image { return Image(t.mem[:]) }

// Init formats the tag memory (UID, lock bytes, Capability Container) and
// stores ndefMsg as its NDEF Message TLV.
func (t *Tag) Init(uid7 [7]byte, ndefMsg []byte, writable bool) error {
	img := t.Image()
	if !img.FitsNDEF(len(ndefMsg)) {
		return ndef.ErrBufferTooSmall
	}
	if err := img.Format(uid7, writable); err != nil {
		return err
	}
	t.writable = writable
	return img.SetNDEFMessage(ndefMsg)
}

// SetNDEFMessage replaces the NDEF Message TLV at block 4. A message that
// does not fit returns ndef.ErrBufferTooSmall and leaves the old one intact.
func (t *Tag) SetNDEFMessage(ndefMsg []byte) error { return t.Image().SetNDEFMessage(ndefMsg) }

// ExtractNDEFMessage returns the stored NDEF message, aliasing tag memory.
func (t *Tag) ExtractNDEFMessage() ([]byte, error) { return t.Image().ExtractNDEFMessage() }

// NDEFMessage copies the stored NDEF message into dst.
func (t *Tag) NDEFMessage(dst []byte) (int, error) { return t.Image().NDEFMessage(dst) }

// ReadCount returns the number of READ commands processed.
func (t *Tag) ReadCount() uint32 { return t.reads.Load() }

// WriteCount returns the number of WRITE commands processed.
func (t *Tag) WriteCount() uint32 { return t.writes.Load() }

// HandleCommand processes a CRC-stripped ISO/IEC 14443-3A Type 2 command in
// rx and writes the reply into txBuf. It returns the reply length in bits
// (4 for ACK/NAK, 0 for no reply) and whether the front end must append a
// CRC.
func (t *Tag) HandleCommand(rx []byte, txBuf []byte) (txBits int, appendCRC bool) {
	if len(rx) < 2 || len(txBuf) < 16 {
		return 0, false
	}
	const blocks = MemorySize / BlockSize
	switch rx[0] {
	case cmdRead:
		startBlk := int(rx[1])
		for i := 0; i < 4; i++ {
			off := ((startBlk + i) % blocks) * BlockSize
			copy(txBuf[i*4:(i+1)*4], t.mem[off:off+4])
		}
		t.reads.Add(1)
		return 16 * 8, true

	case cmdWrite:
		if len(rx) < 6 {
			txBuf[0] = nakInvalidArg
			return 4, false
		}
		blk := int(rx[1])
		if !t.writable || blk < FirstDataPage || blk >= blocks {
			txBuf[0] = nakWriteProtect
			return 4, false
		}
		off := blk * BlockSize
		copy(t.mem[off:off+4], rx[2:6])
		t.writes.Add(1)
		txBuf[0] = ack
		return 4, false

	case cmdSectorSelect:
		txBuf[0] = ack
		return 4, false

	default: // HALT and unknown commands: no reply
		return 0, false
	}
}
