// Package type4 emulates an NFC Forum Type 4A Tag: the NDEF Tag Application
// (capability container E103 and NDEF file E104) behind ISO 7816-4 APDUs,
// with optional ISO-DEP framing for front ends that pass raw frames.
package type4

import (
	"encoding/binary"
	"sync/atomic"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

// MaxNDEFSize is the largest NDEF message the tag stores.
const MaxNDEFSize = 1024

var _ ndef.Publisher = (*Tag)(nil)

type selectedFile uint8

const (
	fileNone selectedFile = iota
	fileCC
	fileNDEF
)

// NFC Forum NDEF Tag Application v2.0 AID: D2 76 00 00 85 01 01.
var ndefAppAID = [7]byte{0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01}

// Tag emulates an NFC Forum Type 4A Tag: ISO-DEP (ISO/IEC 14443-4) framing in
// HandleCommand, over the NDEF Tag Application's ISO 7816-4 file system in
// HandleAPDU. HandleCommand and HandleAPDU are allocation-free and safe to
// call from an interrupt handler.
type Tag struct {
	ccFile      [15]byte
	ndefFile    [2 + MaxNDEFSize]byte
	writable    bool
	appSelected bool
	selFile     selectedFile
	reads       atomic.Uint32
	writes      atomic.Uint32
}

// Init formats the Type 4 Tag Capability Container (E103) and NDEF File (E104).
func (t *Tag) Init(ndefMsg []byte, writable bool) error {
	if len(ndefMsg) > MaxNDEFSize {
		return ndef.ErrBufferTooSmall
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
		byte((2 + MaxNDEFSize) >> 8), byte((2 + MaxNDEFSize) & 0xFF),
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
func (t *Tag) ResetSession() {
	t.appSelected = false
	t.selFile = fileNone
}

// SetNDEFMessage updates the Type 4A NDEF file contents (E104).
func (t *Tag) SetNDEFMessage(ndefMsg []byte) error {
	if len(ndefMsg) > MaxNDEFSize {
		return ndef.ErrBufferTooSmall
	}
	binary.BigEndian.PutUint16(t.ndefFile[0:2], uint16(len(ndefMsg)))
	copy(t.ndefFile[2:], ndefMsg)
	return nil
}

// NDEFMessage copies the NDEF message stored in file E104 into dst.
func (t *Tag) NDEFMessage(dst []byte) (int, error) {
	msg := t.Message()
	if len(msg) > len(dst) {
		return 0, ndef.ErrBufferTooSmall
	}
	return copy(dst, msg), nil
}

// Message returns the NDEF message stored in file E104, aliasing tag memory.
func (t *Tag) Message() []byte {
	n := int(binary.BigEndian.Uint16(t.ndefFile[0:2]))
	if n > MaxNDEFSize {
		n = MaxNDEFSize
	}
	return t.ndefFile[2 : 2+n]
}

// HandleCommand processes an ISO14443-4 RATS, S-block, R-block, or I-block APDU
// and writes the response into txBuf, returning (txBits, appendCRC).
func (t *Tag) HandleCommand(rx []byte, txBuf []byte) (txBits int, appendCRC bool) {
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
	respLen := t.HandleAPDU(apdu, txBuf[hdrLen:])
	return (hdrLen + respLen) * 8, true
}

func putSW(dst []byte, sw uint16) int {
	dst[0] = byte(sw >> 8)
	dst[1] = byte(sw)
	return 2
}

// HandleAPDU processes one ISO 7816-4 command APDU addressed to the NDEF Tag
// Application (SELECT, READ BINARY, UPDATE BINARY) and writes the response
// APDU, data followed by the status word, into resp. It returns the response
// length. A front end that terminates ISO-DEP itself (for example a PN532 in
// target mode) calls it directly; call ResetSession when its session ends.
func (t *Tag) HandleAPDU(apdu []byte, resp []byte) int {
	if len(resp) < 2 {
		return 0
	}
	if len(apdu) < 4 {
		return putSW(resp, 0x6700) // wrong length
	}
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
					t.selFile = fileNone
					return putSW(resp, 0x9000)
				}
			}
			return putSW(resp, 0x6A82)
		}
		if (p1 == 0x00) && (p2 == 0x0C || p2 == 0x00) && lc == 2 && t.appSelected {
			fid := binary.BigEndian.Uint16(data)
			switch fid {
			case 0xE103:
				t.selFile = fileCC
				return putSW(resp, 0x9000)
			case 0xE104:
				t.selFile = fileNDEF
				return putSW(resp, 0x9000)
			default:
				return putSW(resp, 0x6A82)
			}
		}
		return putSW(resp, 0x6A86)

	case 0xB0: // READ BINARY
		if len(apdu) < 5 || !t.appSelected || t.selFile == fileNone {
			return putSW(resp, 0x6986)
		}
		offset := int(binary.BigEndian.Uint16(apdu[2:4]))
		le := int(apdu[4])
		if le == 0 {
			le = 256
		}
		var src []byte
		if t.selFile == fileCC {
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
		if len(apdu) < 5 || !t.appSelected || t.selFile != fileNDEF {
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
