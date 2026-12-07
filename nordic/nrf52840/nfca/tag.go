package nfca

import (
	"encoding/binary"
	"sync/atomic"
)

const (
	// Type 2 Tag memory capacity (256 blocks * 4 bytes = 1024 bytes).
	Type2TagMemorySize = 1024
	Type2BlockSize     = 4
	Type2FirstDataPage = 4

	// Type 2 Tag command opcodes & 4-bit ACK/NAK responses.
	cmdT2Read         byte = 0x30
	cmdT2Write        byte = 0xA2
	cmdT2SectorSelect byte = 0xC2
	cmdT2Halt         byte = 0x50
	t2Ack             byte = 0x0A
	t2NakWriteProtect byte = 0x00
	t2NakInvalidArg   byte = 0x01

	// Type 2 Tag TLV tags.
	tlvNull       byte = 0x00
	tlvNDEF       byte = 0x03
	tlvTerminator byte = 0xFE

	// Type 4A ISO-DEP / ISO 7816-4 constants.
	MaxType4NDEFSize = 1024
)

// Type2Tag emulates an NFC Forum Type 2 Tag (NTAG21x-compatible 4-byte page layout).
// HandleCommand is allocation-free and safe to invoke directly from NRF_NFCT ISR context.
type Type2Tag struct {
	mem        [Type2TagMemorySize]byte
	usedBlocks uint16
	writable   bool
	reads      atomic.Uint32
	writes     atomic.Uint32
}

// Init formats the Type 2 Tag internal memory (Blocks 0..2 UID/BCC/Lock, Block 3
// Capability Container E1 10 <size/8> <access>, Block 4+ NDEF Message TLV + 0xFE).
func (t *Type2Tag) Init(uid7 [7]byte, ndefMsg []byte, writable bool) error {
	maxDataBytes := Type2TagMemorySize - (Type2FirstDataPage * Type2BlockSize)
	tlvHdrLen := 2
	if len(ndefMsg) >= 0xFF {
		tlvHdrLen = 4
	}
	if tlvHdrLen+len(ndefMsg)+1 > maxDataBytes {
		return ErrBufferTooSmall
	}

	for i := range t.mem {
		t.mem[i] = 0
	}
	t.writable = writable
	t.usedBlocks = Type2TagMemorySize / Type2BlockSize

	// Blocks 0..2: 7-byte UID + BCC0 + UID[3..6] + BCC1 + Internal/Lock bytes.
	t.mem[0] = uid7[0]
	t.mem[1] = uid7[1]
	t.mem[2] = uid7[2]
	t.mem[3] = 0x88 ^ uid7[0] ^ uid7[1] ^ uid7[2] // Cascade tag 0x88 XOR UID0..2
	t.mem[4] = uid7[3]
	t.mem[5] = uid7[4]
	t.mem[6] = uid7[5]
	t.mem[7] = uid7[6]
	t.mem[8] = uid7[3] ^ uid7[4] ^ uid7[5] ^ uid7[6]
	t.mem[9] = 0x48 // Internal byte

	// Block 3 (offset 12..15): Capability Container (CC).
	t.mem[12] = 0xE1 // NFC Forum Magic Number
	t.mem[13] = 0x10 // Version 1.0
	t.mem[14] = byte(maxDataBytes / 8)
	if writable {
		t.mem[15] = 0x00 // Read/Write unrestricted
	} else {
		t.mem[15] = 0x0F // Read-Only
	}

	return t.SetNDEFMessage(ndefMsg)
}

// SetNDEFMessage updates the NDEF Message TLV stored at Block 4 (byte offset 16).
func (t *Type2Tag) SetNDEFMessage(ndefMsg []byte) error {
	maxDataBytes := Type2TagMemorySize - 16
	off := 16
	if len(ndefMsg) < 0xFF {
		if 2+len(ndefMsg)+1 > maxDataBytes {
			return ErrBufferTooSmall
		}
		t.mem[off] = tlvNDEF
		t.mem[off+1] = byte(len(ndefMsg))
		off += 2
	} else {
		if 4+len(ndefMsg)+1 > maxDataBytes {
			return ErrBufferTooSmall
		}
		t.mem[off] = tlvNDEF
		t.mem[off+1] = 0xFF
		binary.BigEndian.PutUint16(t.mem[off+2:off+4], uint16(len(ndefMsg)))
		off += 4
	}
	off += copy(t.mem[off:], ndefMsg)
	t.mem[off] = tlvTerminator
	return nil
}

// ExtractNDEFMessage locates and returns the NDEF Message bytes from the Type 2 Tag's TLV area.
func (t *Type2Tag) ExtractNDEFMessage() ([]byte, error) {
	p := 16
	for p < len(t.mem) {
		tag := t.mem[p]
		p++
		switch tag {
		case tlvNull:
			continue
		case tlvTerminator:
			return nil, nil
		default:
			if p >= len(t.mem) {
				return nil, ErrMalformedNDEF
			}
			var length int
			if t.mem[p] == 0xFF {
				if p+3 > len(t.mem) {
					return nil, ErrMalformedNDEF
				}
				length = int(binary.BigEndian.Uint16(t.mem[p+1 : p+3]))
				p += 3
			} else {
				length = int(t.mem[p])
				p++
			}
			if p+length > len(t.mem) {
				return nil, ErrMalformedNDEF
			}
			if tag == tlvNDEF {
				return t.mem[p : p+length], nil
			}
			p += length
		}
	}
	return nil, nil
}

// ReadCount returns the number of Type 2 READ commands processed.
func (t *Type2Tag) ReadCount() uint32 { return t.reads.Load() }

// WriteCount returns the number of Type 2 WRITE commands processed.
func (t *Type2Tag) WriteCount() uint32 { return t.writes.Load() }

// HandleCommand processes a CRC-stripped ISO14443-3A Type 2 Tag command in rx
// and writes any response into txBuf, returning (txBits, appendCRC).
func (t *Type2Tag) HandleCommand(rx []byte, txBuf []byte) (txBits int, appendCRC bool) {
	if len(rx) < 2 || len(txBuf) < 16 {
		return 0, false
	}
	switch rx[0] {
	case cmdT2Read:
		startBlk := int(rx[1])
		for i := 0; i < 4; i++ {
			blk := (startBlk + i) % int(t.usedBlocks)
			off := blk * Type2BlockSize
			copy(txBuf[i*4:(i+1)*4], t.mem[off:off+4])
		}
		t.reads.Add(1)
		return 16 * 8, true

	case cmdT2Write:
		if len(rx) < 6 {
			txBuf[0] = t2NakInvalidArg
			return 4, false
		}
		blk := int(rx[1])
		if !t.writable || blk < Type2FirstDataPage || blk >= int(t.usedBlocks) {
			txBuf[0] = t2NakWriteProtect
			return 4, false
		}
		off := blk * Type2BlockSize
		copy(t.mem[off:off+4], rx[2:6])
		t.writes.Add(1)
		txBuf[0] = t2Ack
		return 4, false

	case cmdT2SectorSelect:
		txBuf[0] = t2Ack
		return 4, false

	case cmdT2Halt:
		return 0, false

	default:
		return 0, false
	}
}

type t4SelectedFile uint8

const (
	t4FileNone t4SelectedFile = iota
	t4FileCC
	t4FileNDEF
)

// NFC Forum NDEF Tag Application v2.0 AID: D2 76 00 00 85 01 01.
var ndefAppAID = [7]byte{0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01}

// Type4ATag emulates an NFC Forum Type 4A Tag (ISO-DEP / ISO 14443-4 + ISO 7816-4 APDUs).
// HandleCommand is allocation-free and safe to invoke directly from NRF_NFCT ISR context.
type Type4ATag struct {
	ccFile      [15]byte
	ndefFile    [2 + MaxType4NDEFSize]byte
	writable    bool
	appSelected bool
	selFile     t4SelectedFile
	reads       atomic.Uint32
	writes      atomic.Uint32
}

// Init formats the Type 4A Tag Capability Container (E103) and NDEF File (E104).
func (t *Type4ATag) Init(ndefMsg []byte, writable bool) error {
	if len(ndefMsg) > MaxType4NDEFSize {
		return ErrBufferTooSmall
	}
	t.writable = writable
	t.ResetSession()

	// 15-byte Type 4 Tag v2.0 Capability Container (File E103):
	// [0..1] CCLEN = 0x000F, [2] MappingVersion = 0x20, [3..4] MLe = 0x003B,
	// [5..6] MLc = 0x0034, [7..14] NDEF File Control TLV (T=0x04, L=0x06, FileID=E104, MaxSize, RdAccess=00, WrAccess=00/FF).
	t.ccFile = [15]byte{
		0x00, 0x0F,
		0x20,
		0x00, 0x3B,
		0x00, 0x34,
		0x04, 0x06,
		0xE1, 0x04,
		byte((2 + MaxType4NDEFSize) >> 8), byte((2 + MaxType4NDEFSize) & 0xFF),
		0x00,
		0xFF,
	}
	if writable {
		t.ccFile[14] = 0x00
	}

	binary.BigEndian.PutUint16(t.ndefFile[0:2], uint16(len(ndefMsg)))
	copy(t.ndefFile[2:], ndefMsg)
	return nil
}

// ResetSession resets transient ISO-DEP selection state upon RF field loss or RATS.
func (t *Type4ATag) ResetSession() {
	t.appSelected = false
	t.selFile = t4FileNone
}

// SetNDEFMessage updates the Type 4A NDEF file contents (E104).
func (t *Type4ATag) SetNDEFMessage(ndefMsg []byte) error {
	if len(ndefMsg) > MaxType4NDEFSize {
		return ErrBufferTooSmall
	}
	binary.BigEndian.PutUint16(t.ndefFile[0:2], uint16(len(ndefMsg)))
	copy(t.ndefFile[2:], ndefMsg)
	return nil
}

// NDEFMessage returns the active NDEF message slice stored in File E104.
func (t *Type4ATag) NDEFMessage() []byte {
	n := int(binary.BigEndian.Uint16(t.ndefFile[0:2]))
	if n > MaxType4NDEFSize {
		n = MaxType4NDEFSize
	}
	return t.ndefFile[2 : 2+n]
}

// HandleCommand processes an ISO14443-4 RATS, S-block, R-block, or I-block APDU
// and writes the response into txBuf, returning (txBits, appendCRC).
func (t *Type4ATag) HandleCommand(rx []byte, txBuf []byte) (txBits int, appendCRC bool) {
	if len(rx) == 0 || len(txBuf) < 8 {
		return 0, false
	}

	// RATS (Request for Answer To Select): 0xE0 <FSDI|CID>
	if rx[0] == 0xE0 && len(rx) >= 2 {
		t.ResetSession()
		// ATS: TL=0x05, T0=0x78 (TA1/TB1/TC1 present, FSCI=8 -> 256B), TA1=0x80 (106 kbps), TB1=0x70, TC1=0x02.
		ats := [5]byte{0x05, 0x78, 0x80, 0x70, 0x02}
		copy(txBuf[:5], ats[:])
		return 5 * 8, true
	}

	// HLTA (0x50 0x00)
	if rx[0] == 0x50 {
		return 0, false
	}

	pcb := rx[0]
	// ISO-DEP S-block DESELECT (0xC2) or WTX.
	if (pcb & 0xC0) == 0xC0 {
		t.ResetSession()
		txBuf[0] = pcb
		return 8, true
	}

	// ISO-DEP R-block (0xA2/0xA3/0xB2/0xB3): echo R(ACK) with block number.
	if (pcb & 0xC0) == 0x80 {
		txBuf[0] = 0xA2 | (pcb & 0x01)
		return 8, true
	}

	// ISO-DEP I-block: bit 7..6 == 00, bit 1 == 1 (0x02 or 0x03; bit 3 = CID present).
	if (pcb & 0xC0) != 0x00 {
		return 0, false
	}
	hdrLen := 1
	if (pcb & 0x08) != 0 { // CID byte follows PCB
		hdrLen++
	}
	if len(rx) < hdrLen+4 {
		return 0, false
	}
	copy(txBuf[:hdrLen], rx[:hdrLen])
	apdu := rx[hdrLen:]
	respLen := t.handleAPDU(apdu, txBuf[hdrLen:])
	return (hdrLen + respLen) * 8, true
}

func putSW(dst []byte, sw uint16) int {
	dst[0] = byte(sw >> 8)
	dst[1] = byte(sw)
	return 2
}

func (t *Type4ATag) handleAPDU(apdu []byte, resp []byte) int {
	cla, ins, p1, p2 := apdu[0], apdu[1], apdu[2], apdu[3]
	if cla != 0x00 {
		return putSW(resp, 0x6E00) // CLA not supported
	}

	switch ins {
	case 0xA4: // SELECT
		if len(apdu) < 5 {
			return putSW(resp, 0x6700)
		}
		lc := int(apdu[4])
		if len(apdu) < 5+lc {
			return putSW(resp, 0x6700)
		}
		data := apdu[5 : 5+lc]
		if p1 == 0x04 && p2 == 0x00 {
			if lc == len(ndefAppAID) {
				match := true
				for i := range ndefAppAID {
					if data[i] != ndefAppAID[i] {
						match = false
						break
					}
				}
				if match {
					t.appSelected = true
					t.selFile = t4FileNone
					return putSW(resp, 0x9000)
				}
			}
			return putSW(resp, 0x6A82)
		}
		if (p1 == 0x00) && (p2 == 0x0C || p2 == 0x00) && lc == 2 && t.appSelected {
			fid := binary.BigEndian.Uint16(data)
			switch fid {
			case 0xE103:
				t.selFile = t4FileCC
				return putSW(resp, 0x9000)
			case 0xE104:
				t.selFile = t4FileNDEF
				return putSW(resp, 0x9000)
			default:
				return putSW(resp, 0x6A82)
			}
		}
		return putSW(resp, 0x6A86)

	case 0xB0: // READ BINARY
		if len(apdu) < 5 || !t.appSelected || t.selFile == t4FileNone {
			return putSW(resp, 0x6986)
		}
		offset := int(binary.BigEndian.Uint16(apdu[2:4]))
		le := int(apdu[4])
		if le == 0 {
			le = 256
		}
		var src []byte
		if t.selFile == t4FileCC {
			src = t.ccFile[:]
		} else {
			src = t.ndefFile[:]
		}
		if offset > len(src) {
			return putSW(resp, 0x6B00)
		}
		avail := len(src) - offset
		if le > avail {
			le = avail
		}
		if le+2 > len(resp) {
			le = len(resp) - 2
		}
		copy(resp[:le], src[offset:offset+le])
		t.reads.Add(1)
		return le + putSW(resp[le:], 0x9000)

	case 0xD6: // UPDATE BINARY
		if len(apdu) < 5 || !t.appSelected || t.selFile != t4FileNDEF {
			return putSW(resp, 0x6986)
		}
		if !t.writable {
			return putSW(resp, 0x6982) // Security status / write-protected
		}
		offset := int(binary.BigEndian.Uint16(apdu[2:4]))
		lc := int(apdu[4])
		if len(apdu) < 5+lc || offset+lc > len(t.ndefFile) {
			return putSW(resp, 0x6B00)
		}
		copy(t.ndefFile[offset:offset+lc], apdu[5:5+lc])
		t.writes.Add(1)
		return putSW(resp, 0x9000)

	default:
		return putSW(resp, 0x6D00) // INS not supported
	}
}
