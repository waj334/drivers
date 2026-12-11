// Package zigbee implements a portable Zigbee PRO / Zigbee 3.0 protocol driver
// (Zigbee Beacons, Matyas-Meyer-Oseas AES-MMO key hashing, NWK header & Security
// Level 5 AES-128-CCM* network encryption, APS Data/ACK framing, and Zigbee
// Cluster Library ZCL framing for Basic, Identify, On/Off, and Temperature
// Measurement clusters) over any IEEE 802.15.4 Link.
//
// AES runs on the aes.Block given to NewNode and to the NWK and hash
// functions, so a hardware engine (for example the nRF52840 ECB) is selected
// by type.
package zigbee

import (
	"encoding/binary"
	"errors"

	"pkg.si-go.dev/chip/core/hal/aes"
)

const (
	ProtocolVersionZigbeePRO uint8  = 2
	StackProfileZigbeePRO    uint8  = 2
	CoordinatorShortAddr     uint16 = 0x0000
	BroadcastAllRoutersCoord uint16 = 0xFFFC
	BroadcastRxOnWhenIdle    uint16 = 0xFFFD
	BroadcastAllDevices      uint16 = 0xFFFF
	DefaultRadius            uint8  = 30

	// NWK Frame Types
	NWKFrameData    uint8 = 0
	NWKFrameCommand uint8 = 1

	// NWK Security Key Identifiers (bits 4:3 of SecurityControl)
	NWKKeyIDDataKey      uint8 = 0
	NWKKeyIDNetworkKey   uint8 = 1
	NWKKeyIDKeyTransport uint8 = 2
	NWKKeyIDKeyLoad      uint8 = 3
)

// DefaultTrustCenterLinkKey is the standard Zigbee Alliance 09 ("ZigBeeAlliance09")
// global Trust Center link key used in Zigbee Home Automation / Zigbee 3.0 centralized networks.
var DefaultTrustCenterLinkKey = [16]byte{
	'Z', 'i', 'g', 'B', 'e', 'e', 'A', 'l', 'l', 'i', 'a', 'n', 'c', 'e', '0', '9',
}

var (
	ErrFrameTooLarge  = errors.New("zigbee: frame exceeds 802.15.4 MTU")
	ErrMalformedFrame = errors.New("zigbee: malformed Beacon, NWK, APS, or ZCL frame")
	ErrAuthFailed     = errors.New("zigbee: NWK AES-128-CCM* MIC verification failed")
)

// AESMMO computes the Zigbee PRO Annex B.1.3 128-bit Matyas-Meyer-Oseas hash
// over msg with the block cipher b. msg must be shorter than 2^13 bytes.
func AESMMO[B aes.Block](b B, msg []byte) ([16]byte, error) {
	var h [16]byte
	full := len(msg) &^ 15
	for off := 0; off < full; off += 16 {
		var blk [16]byte
		copy(blk[:], msg[off:off+16])
		if err := mmoStep(b, &h, blk); err != nil {
			return h, err
		}
	}
	// Pad per Zigbee PRO B.1.3.2 (messages < 2^13 bytes): 0x80, zeros, then
	// the 16-bit big-endian bit length, filling one or two blocks.
	var tail [32]byte
	r := copy(tail[:], msg[full:])
	tail[r] = 0x80
	tailLen := 16
	if r+1+2 > 16 {
		tailLen = 32
	}
	binary.BigEndian.PutUint16(tail[tailLen-2:tailLen], uint16(len(msg)*8))
	for off := 0; off < tailLen; off += 16 {
		var blk [16]byte
		copy(blk[:], tail[off:off+16])
		if err := mmoStep(b, &h, blk); err != nil {
			return h, err
		}
	}
	return h, nil
}

func mmoStep[B aes.Block](b B, h *[16]byte, blk [16]byte) error {
	enc, err := b.EncryptBlock(*h, blk)
	if err != nil {
		return err
	}
	for j := range h {
		h[j] = enc[j] ^ blk[j]
	}
	return nil
}

// KeyHash implements the Zigbee PRO Annex B.1.4 Keyed Hash Function for Message
// Authentication (HMAC-AES-MMO), used to derive Key-Transport (input=0x00) and
// Key-Load (input=0x02) keys from a 128-bit Link Key.
func KeyHash[B aes.Block](b B, key [16]byte, input byte) ([16]byte, error) {
	var inner [17]byte
	for i := 0; i < 16; i++ {
		inner[i] = key[i] ^ 0x36
	}
	inner[16] = input
	h1, err := AESMMO(b, inner[:])
	if err != nil {
		return h1, err
	}
	var outer [32]byte
	for i := 0; i < 16; i++ {
		outer[i] = key[i] ^ 0x5C
	}
	copy(outer[16:32], h1[:])
	return AESMMO(b, outer[:])
}

// Beacon holds a parsed 15-byte Zigbee PRO MAC Beacon payload.
type Beacon struct {
	ProtocolID        uint8
	StackProfile      uint8
	ProtocolVersion   uint8
	RouterCapacity    bool
	DeviceDepth       uint8
	EndDeviceCapacity bool
	ExtendedPANID     [8]byte // Big-endian EUI-64
	TxOffset          uint32  // 24-bit
	UpdateID          uint8
}

// EncodeBeacon writes a 15-byte Zigbee PRO Beacon payload into dst.
func EncodeBeacon(b *Beacon, dst []byte) (int, error) {
	if len(dst) < 15 {
		return 0, ErrFrameTooLarge
	}
	dst[0] = b.ProtocolID
	b1 := (b.StackProfile & 0x0F) | ((b.ProtocolVersion & 0x0F) << 4)
	var b2 byte
	if b.RouterCapacity {
		b2 |= 1 << 2
	}
	b2 |= (b.DeviceDepth & 0x0F) << 3
	if b.EndDeviceCapacity {
		b2 |= 1 << 7
	}
	dst[1] = b1
	dst[2] = b2
	for i := 0; i < 8; i++ {
		dst[3+i] = b.ExtendedPANID[7-i]
	}
	dst[11] = byte(b.TxOffset)
	dst[12] = byte(b.TxOffset >> 8)
	dst[13] = byte(b.TxOffset >> 16)
	dst[14] = b.UpdateID
	return 15, nil
}

// DecodeBeacon parses a Zigbee PRO Beacon payload (ignoring the 2-byte 802.15.4
// Superframe Specification if caller passes the MAC beacon payload starting at SuperframeSpec).
func DecodeBeacon(src []byte) (Beacon, error) {
	var b Beacon
	// If src includes the 2-byte 802.15.4 Superframe Spec + 1-byte GTS + 1-byte PendingAddr (4 bytes + 15 = 19 bytes), strip 4B.
	if len(src) == 19 && src[4] == 0x00 {
		src = src[4:]
	}
	if len(src) < 15 || src[0] != 0x00 {
		return b, ErrMalformedFrame
	}
	b.ProtocolID = src[0]
	b.StackProfile = src[1] & 0x0F
	b.ProtocolVersion = (src[1] >> 4) & 0x0F
	b.RouterCapacity = (src[2] & (1 << 2)) != 0
	b.DeviceDepth = (src[2] >> 3) & 0x0F
	b.EndDeviceCapacity = (src[2] & (1 << 7)) != 0
	for i := 0; i < 8; i++ {
		b.ExtendedPANID[i] = src[10-i]
	}
	b.TxOffset = uint32(src[11]) | (uint32(src[12]) << 8) | (uint32(src[13]) << 16)
	b.UpdateID = src[14]
	return b, nil
}

// NWKFrame represents a Zigbee PRO Network Layer (NWK) frame.
type NWKFrame struct {
	FrameType     uint8 // NWKFrameData (0) or NWKFrameCommand (1)
	DiscoverRoute uint8
	Security      bool
	DstShort      uint16
	SrcShort      uint16
	Radius        uint8
	SeqNum        uint8
	HasDstIEEE    bool
	DstIEEE       [8]byte // Big-endian EUI-64
	HasSrcIEEE    bool
	SrcIEEE       [8]byte // Big-endian EUI-64

	// Auxiliary Security Header (populated when Security == true)
	FrameCounter uint32
	AuxSrcIEEE   [8]byte // Big-endian EUI-64
	KeySeqNum    uint8

	Payload []byte // APS PDU (or NWK command)
}

func putLE64FromEUI(dst []byte, eui [8]byte) {
	for i := 0; i < 8; i++ {
		dst[i] = eui[7-i]
	}
}

func getEUI64FromLE(src []byte) (eui [8]byte) {
	for i := 0; i < 8; i++ {
		eui[i] = src[7-i]
	}
	return eui
}

// buildZigbeeNonce constructs the 13-byte Zigbee PRO §4.5.2.2 CCM* nonce:
// SourceIEEEAddr (8B little-endian) || FrameCounter (4B little-endian) || SecurityControl (1B, with Level=5).
func buildZigbeeNonce(srcIEEE [8]byte, frameCounter uint32, effectiveSecCtrl byte) [13]byte {
	var nonce [13]byte
	putLE64FromEUI(nonce[0:8], srcIEEE)
	binary.LittleEndian.PutUint32(nonce[8:12], frameCounter)
	nonce[12] = effectiveSecCtrl
	return nonce
}

// EncodeNWKFrame serializes f into dst. When f.Security is true, it applies
// Zigbee PRO Security Level 5 (AES-128-CCM* Enc-MIC-32 with Network Key, zeroing
// the on-air SecurityLevel bits [2:0] per Zigbee PRO §4.3.1.1).
func EncodeNWKFrame[B aes.Block](b B, f *NWKFrame, networkKey [16]byte, dst []byte) (int, error) {
	if len(dst) < 24 {
		return 0, ErrFrameTooLarge
	}
	radius := f.Radius
	if radius == 0 {
		radius = DefaultRadius
	}

	var fc uint16
	fc |= uint16(f.FrameType & 0x03)
	fc |= uint16(ProtocolVersionZigbeePRO&0x0F) << 2
	fc |= uint16(f.DiscoverRoute&0x03) << 6
	if f.Security {
		fc |= 1 << 9
	}
	if f.HasDstIEEE {
		fc |= 1 << 11
	}
	if f.HasSrcIEEE {
		fc |= 1 << 12
	}

	binary.LittleEndian.PutUint16(dst[0:2], fc)
	binary.LittleEndian.PutUint16(dst[2:4], f.DstShort)
	binary.LittleEndian.PutUint16(dst[4:6], f.SrcShort)
	dst[6] = radius
	dst[7] = f.SeqNum
	p := 8

	if f.HasDstIEEE {
		if p+8 > len(dst) {
			return 0, ErrFrameTooLarge
		}
		putLE64FromEUI(dst[p:p+8], f.DstIEEE)
		p += 8
	}
	if f.HasSrcIEEE {
		if p+8 > len(dst) {
			return 0, ErrFrameTooLarge
		}
		putLE64FromEUI(dst[p:p+8], f.SrcIEEE)
		p += 8
	}

	if !f.Security {
		if p+len(f.Payload) > len(dst) {
			return 0, ErrFrameTooLarge
		}
		copy(dst[p:], f.Payload)
		return p + len(f.Payload), nil
	}

	// NWK Auxiliary Header (14 bytes):
	// SecurityControl (1B: KeyId=01 NetworkKey << 3 | ExtendedNonce=1 << 5)
	// + FrameCounter (4B LE) + SourceIEEE (8B LE) + KeySeqNum (1B).
	if p+14+len(f.Payload)+4 > len(dst) {
		return 0, ErrFrameTooLarge
	}
	secCtrlPos := p
	onAirSecCtrl := byte((NWKKeyIDNetworkKey << 3) | (1 << 5)) // Level bits [2:0] = 0 on air!
	effSecCtrl := onAirSecCtrl | 0x05                          // Level 5 (Enc-MIC-32) during CCM*!

	dst[p] = effSecCtrl
	binary.LittleEndian.PutUint32(dst[p+1:p+5], f.FrameCounter)
	putLE64FromEUI(dst[p+5:p+13], f.AuxSrcIEEE)
	dst[p+13] = f.KeySeqNum
	p += 14

	nonce := buildZigbeeNonce(f.AuxSrcIEEE, f.FrameCounter, effSecCtrl)
	enc, err := aes.CCMSeal(b, networkKey, nonce[:], dst[:p], f.Payload, 4, dst[p:])
	if err != nil {
		return 0, err
	}
	// Restore on-air obscured SecurityLevel = 000 per Zigbee PRO §4.3.1.1!
	dst[secCtrlPos] = onAirSecCtrl
	return p + len(enc), nil
}

// DecodeNWKFrame parses a Zigbee PRO NWK frame and authenticates/decrypts its
// Security Level 5 AES-128-CCM* payload when the NWK Security bit is set.
func DecodeNWKFrame[B aes.Block](b B, raw []byte, networkKey [16]byte) (NWKFrame, error) {
	var out NWKFrame
	if len(raw) < 8 {
		return out, ErrMalformedFrame
	}
	fc := binary.LittleEndian.Uint16(raw[0:2])
	out.FrameType = uint8(fc & 0x03)
	ver := uint8((fc >> 2) & 0x0F)
	if ver != ProtocolVersionZigbeePRO {
		return out, ErrMalformedFrame
	}
	out.DiscoverRoute = uint8((fc >> 6) & 0x03)
	multicast := (fc & (1 << 8)) != 0
	out.Security = (fc & (1 << 9)) != 0
	srcRoute := (fc & (1 << 10)) != 0
	out.HasDstIEEE = (fc & (1 << 11)) != 0
	out.HasSrcIEEE = (fc & (1 << 12)) != 0

	out.DstShort = binary.LittleEndian.Uint16(raw[2:4])
	out.SrcShort = binary.LittleEndian.Uint16(raw[4:6])
	out.Radius = raw[6]
	out.SeqNum = raw[7]
	p := 8

	if multicast {
		if p+1 > len(raw) {
			return out, ErrMalformedFrame
		}
		p++
	}
	if out.HasDstIEEE {
		if p+8 > len(raw) {
			return out, ErrMalformedFrame
		}
		out.DstIEEE = getEUI64FromLE(raw[p : p+8])
		p += 8
	}
	if out.HasSrcIEEE {
		if p+8 > len(raw) {
			return out, ErrMalformedFrame
		}
		out.SrcIEEE = getEUI64FromLE(raw[p : p+8])
		p += 8
	}
	if srcRoute {
		if p+2 > len(raw) {
			return out, ErrMalformedFrame
		}
		relayCount := int(raw[p])
		p += 2 + relayCount*2
		if p > len(raw) {
			return out, ErrMalformedFrame
		}
	}

	if !out.Security {
		out.Payload = make([]byte, len(raw)-p)
		copy(out.Payload, raw[p:])
		return out, nil
	}

	// Parse Auxiliary Security Header.
	if p+5 > len(raw) {
		return out, ErrMalformedFrame
	}
	secCtrlPos := p
	onAirSecCtrl := raw[p]
	extNonce := (onAirSecCtrl & (1 << 5)) != 0
	keyID := (onAirSecCtrl >> 3) & 0x03
	out.FrameCounter = binary.LittleEndian.Uint32(raw[p+1 : p+5])
	p += 5

	if extNonce {
		if p+8 > len(raw) {
			return out, ErrMalformedFrame
		}
		out.AuxSrcIEEE = getEUI64FromLE(raw[p : p+8])
		p += 8
	} else if out.HasSrcIEEE {
		out.AuxSrcIEEE = out.SrcIEEE
	} else {
		return out, ErrMalformedFrame
	}

	if keyID == NWKKeyIDNetworkKey {
		if p+1 > len(raw) {
			return out, ErrMalformedFrame
		}
		out.KeySeqNum = raw[p]
		p++
	}

	effSecCtrl := (onAirSecCtrl &^ 0x07) | 0x05
	aad := make([]byte, p)
	copy(aad, raw[:p])
	aad[secCtrlPos] = effSecCtrl

	nonce := buildZigbeeNonce(out.AuxSrcIEEE, out.FrameCounter, effSecCtrl)
	plain := make([]byte, len(raw)-p)
	dec, err := aes.CCMOpen(b, networkKey, nonce[:], aad, raw[p:], 4, plain)
	if err == aes.ErrAuthFailed {
		return out, ErrAuthFailed
	}
	if err != nil {
		return out, err
	}
	out.Payload = dec
	return out, nil
}
