package type2

import (
	"encoding/binary"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

// NFC Forum Type 2 Tag memory layout.
const (
	BlockSize     = 4 // bytes per block (page)
	FirstDataPage = 4 // first block of the data area
	dataOffset    = FirstDataPage * BlockSize
	headerSize    = dataOffset // UID, lock bytes and Capability Container

	tlvNull       byte = 0x00
	tlvNDEF       byte = 0x03
	tlvTerminator byte = 0xFE
)

// Image is the memory of a Type 2 Tag: blocks 0..2 hold the UID and lock
// bytes, block 3 the Capability Container and blocks 4.. the TLV data area.
// It has no command handling, so the same image code serves an emulated tag
// (Tag) and a driver that writes a dual-interface tag chip over I2C.
//
// The slice length is the tag size; it must be a multiple of BlockSize and
// at least 32 bytes.
type Image []byte

// Format writes the UID and lock bytes (blocks 0..2) and the Capability
// Container (block 3), and clears the data area to an empty NDEF TLV.
// The CC size byte advertises the whole data area.
func (img Image) Format(uid7 [7]byte, writable bool) error {
	if len(img) < 2*headerSize || len(img)%BlockSize != 0 {
		return ndef.ErrBufferTooSmall
	}
	for i := range img {
		img[i] = 0
	}
	img[0] = uid7[0]
	img[1] = uid7[1]
	img[2] = uid7[2]
	img[3] = 0x88 ^ uid7[0] ^ uid7[1] ^ uid7[2] // cascade tag 0x88 XOR UID0..2
	img[4] = uid7[3]
	img[5] = uid7[4]
	img[6] = uid7[5]
	img[7] = uid7[6]
	img[8] = uid7[3] ^ uid7[4] ^ uid7[5] ^ uid7[6]
	img[9] = 0x48 // internal byte

	img[12] = 0xE1 // NFC Forum magic number
	img[13] = 0x10 // mapping version 1.0
	img[14] = byte((len(img) - dataOffset) / 8)
	if writable {
		img[15] = 0x00 // read/write unrestricted
	} else {
		img[15] = 0x0F // read-only
	}
	return nil
}

// FitsNDEF reports whether a message of msgLen bytes fits in the data area
// with its TLV header and terminator.
func (img Image) FitsNDEF(msgLen int) bool {
	hdr := 2
	if msgLen >= 0xFF {
		hdr = 4
	}
	return msgLen <= 0xFFFE && hdr+msgLen+1 <= len(img)-dataOffset
}

// SetNDEFMessage writes msg as the NDEF Message TLV at block 4, followed by
// a terminator TLV. It returns ndef.ErrBufferTooSmall, leaving the image
// unchanged, if msg does not fit.
func (img Image) SetNDEFMessage(msg []byte) error {
	if len(img) < dataOffset || !img.FitsNDEF(len(msg)) {
		return ndef.ErrBufferTooSmall
	}
	off := dataOffset
	img[off] = tlvNDEF
	if len(msg) < 0xFF {
		img[off+1] = byte(len(msg))
		off += 2
	} else {
		img[off+1] = 0xFF
		binary.BigEndian.PutUint16(img[off+2:off+4], uint16(len(msg)))
		off += 4
	}
	off += copy(img[off:], msg)
	img[off] = tlvTerminator
	return nil
}

// ExtractNDEFMessage walks the TLVs of the data area and returns the first
// NDEF Message TLV's value, aliasing the image. It returns nil, nil if a
// terminator comes first.
func (img Image) ExtractNDEFMessage() ([]byte, error) {
	p := dataOffset
	for p < len(img) {
		tag := img[p]
		p++
		switch tag {
		case tlvNull:
			continue
		case tlvTerminator:
			return nil, nil
		default:
			if p >= len(img) {
				return nil, ndef.ErrMalformedNDEF
			}
			var length int
			if img[p] == 0xFF {
				if p+3 > len(img) {
					return nil, ndef.ErrMalformedNDEF
				}
				length = int(binary.BigEndian.Uint16(img[p+1 : p+3]))
				p += 3
			} else {
				length = int(img[p])
				p++
			}
			if p+length > len(img) {
				return nil, ndef.ErrMalformedNDEF
			}
			if tag == tlvNDEF {
				return img[p : p+length], nil
			}
			p += length
		}
	}
	return nil, nil
}

// NDEFMessage copies the image's NDEF message into dst (ndef.Publisher).
func (img Image) NDEFMessage(dst []byte) (int, error) {
	msg, err := img.ExtractNDEFMessage()
	if err != nil {
		return 0, err
	}
	if len(msg) > len(dst) {
		return 0, ndef.ErrBufferTooSmall
	}
	return copy(dst, msg), nil
}
