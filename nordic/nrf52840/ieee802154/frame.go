// Package ieee802154 implements a pure-Go IEEE 802.15.4-2006/2015 250 kbps
// O-QPSK 2.4 GHz PHY and MAC driver (channels 11..26, unslotted CSMA-CA,
// Clear Channel Assessment, Energy Detection scan, PAN/Short/Extended EUI-64
// address filtering, automatic 192 us Immediate-ACK turnaround, and hardware
// AES-128-CCM* MAC frame security) for the Nordic Semiconductor nRF52840.
package ieee802154

import (
	"encoding/binary"
	"errors"
	"time"
)

const (
	MinChannel     uint8  = 11 // 2405 MHz
	MaxChannel     uint8  = 26 // 2480 MHz
	AllChannelsMask uint32 = 0x07FFF800 // Bits 11..26

	MaxPSDUSize    = 127
	FCSSize        = 2
	MaxMACFrameLen = MaxPSDUSize - FCSSize // 125 bytes excluding 2-byte hardware CRC-16

	BroadcastPANID     uint16 = 0xFFFF
	BroadcastShortAddr uint16 = 0xFFFF
	UnassignedShort    uint16 = 0xFFFE
)

// FrameType identifies the 3-bit IEEE 802.15.4 MAC Frame Type in FCF[2:0].
type FrameType uint8

const (
	FrameBeacon     FrameType = 0
	FrameData       FrameType = 1
	FrameAck        FrameType = 2
	FrameMACCommand FrameType = 3
)

// AddrMode identifies the 2-bit IEEE 802.15.4 Addressing Mode.
type AddrMode uint8

const (
	AddrNone     AddrMode = 0
	AddrShort    AddrMode = 2 // 16-bit short address
	AddrExtended AddrMode = 3 // 64-bit IEEE EUI-64 extended address (LE on air)
)

// SecurityLevel identifies the 3-bit IEEE 802.15.4 CCM* security level.
type SecurityLevel uint8

const (
	SecNone      SecurityLevel = 0
	SecMIC32     SecurityLevel = 1
	SecMIC64     SecurityLevel = 2
	SecMIC128    SecurityLevel = 3
	SecEnc       SecurityLevel = 4
	SecEncMIC32  SecurityLevel = 5
	SecEncMIC64  SecurityLevel = 6
	SecEncMIC128 SecurityLevel = 7
)

// KeyIDMode identifies the 2-bit Key Identifier Mode in the Auxiliary Security Header.
type KeyIDMode uint8

const (
	KeyIDImplicit KeyIDMode = 0
	KeyIDIndex    KeyIDMode = 1 // 1-byte KeyIndex
	KeyIDSource4  KeyIDMode = 2 // 4-byte KeySource + 1-byte KeyIndex
	KeyIDSource8  KeyIDMode = 3 // 8-byte KeySource + 1-byte KeyIndex
)

// Common IEEE 802.15.4 MAC Command identifiers.
const (
	CmdAssociationRequest  uint8 = 0x01
	CmdAssociationResponse uint8 = 0x02
	CmdDataRequest         uint8 = 0x04
	CmdBeaconRequest       uint8 = 0x07
)

var (
	ErrInvalidChannel = errors.New("ieee802154: channel must be in 11..26")
	ErrFrameTooLarge  = errors.New("ieee802154: frame exceeds 125-byte MAC limit")
	ErrMalformedFrame = errors.New("ieee802154: malformed MAC frame")
	ErrSecurityFailed = errors.New("ieee802154: CCM* frame authentication failed")
	ErrChannelBusy    = errors.New("ieee802154: CSMA-CA channel access failure")
	ErrNoAck          = errors.New("ieee802154: no Immediate-ACK received")
	ErrTimeout        = errors.New("ieee802154: receive timeout")
	ErrRadioBusy      = errors.New("ieee802154: radio owned by another protocol")
)

// ChannelFrequencyMHz converts an IEEE 802.15.4 2.4 GHz channel (11..26) to MHz (2405..2480 MHz).
func ChannelFrequencyMHz(ch uint8) (uint16, error) {
	if ch < MinChannel || ch > MaxChannel {
		return 0, ErrInvalidChannel
	}
	return 2405 + 5*uint16(ch-MinChannel), nil
}

// AuxSecurityHeader holds the IEEE 802.15.4-2006/2015 Auxiliary Security Header fields.
type AuxSecurityHeader struct {
	Level        SecurityLevel
	KeyIDMode    KeyIDMode
	FrameCounter uint32
	KeySource    [8]byte
	KeyIndex     uint8
}

// Frame represents a decoded IEEE 802.15.4 MAC frame.
type Frame struct {
	Type             FrameType
	SecurityEnabled  bool
	FramePending     bool
	AckRequest       bool
	PANIDCompression bool
	Version          uint8 // 0=2003, 1=2006, 2=2015

	Seq uint8

	DstMode  AddrMode
	DstPANID uint16
	DstShort uint16
	DstExt   [8]byte // Big-endian EUI-64 (reversed to LE on air)

	SrcMode  AddrMode
	SrcPANID uint16
	SrcShort uint16
	SrcExt   [8]byte // Big-endian EUI-64 (reversed to LE on air)

	AuxSec  AuxSecurityHeader
	Payload []byte

	RSSI int8
	LQI  uint8
}

// Link abstracts an IEEE 802.15.4 MAC layer for upper-layer stacks (Thread, Zigbee).
type Link interface {
	Channel() uint8
	SetChannel(ch uint8) error
	PANID() uint16
	ShortAddr() uint16
	ExtendedAddr() [8]byte
	NextSeq() uint8
	TransmitFrame(f *Frame) error
	ReceiveFrame(timeout time.Duration) (Frame, error)
}

func securityParams(lvl SecurityLevel) (tagSize int, encrypted bool) {
	switch lvl {
	case SecMIC32:
		return 4, false
	case SecMIC64:
		return 8, false
	case SecMIC128:
		return 16, false
	case SecEnc:
		return 0, true
	case SecEncMIC32:
		return 4, true
	case SecEncMIC64:
		return 8, true
	case SecEncMIC128:
		return 16, true
	default:
		return 0, false
	}
}

// BuildCCMNonce constructs the 13-byte IEEE 802.15.4 CCM* nonce:
// SourceExtAddr (8B big-endian EUI-64) || FrameCounter (4B big-endian) || SecurityControl (1B).
func BuildCCMNonce(srcExt [8]byte, frameCounter uint32, level SecurityLevel) [13]byte {
	var nonce [13]byte
	copy(nonce[0:8], srcExt[:])
	binary.BigEndian.PutUint32(nonce[8:12], frameCounter)
	nonce[12] = byte(level & 0x07)
	return nonce
}

func putReversed8(dst []byte, eui64 [8]byte) {
	for i := 0; i < 8; i++ {
		dst[i] = eui64[7-i]
	}
}

func getReversed8(src []byte) (eui64 [8]byte) {
	for i := 0; i < 8; i++ {
		eui64[i] = src[7-i]
	}
	return eui64
}

// EncodeImmAck writes a 3-byte IEEE 802.15.4 Immediate-ACK PSDU into dst.
func EncodeImmAck(seq uint8, framePending bool, dst []byte) (int, error) {
	if len(dst) < 3 {
		return 0, ErrFrameTooLarge
	}
	fcf := uint16(FrameAck)
	if framePending {
		fcf |= 1 << 4
	}
	binary.LittleEndian.PutUint16(dst[0:2], fcf)
	dst[2] = seq
	return 3, nil
}

// EncodeHeader serializes the MHR (FCF, Seq, Addressing, and optional Aux Security Header)
// of f into dst, returning the MHR byte length.
func EncodeHeader(f *Frame, dst []byte) (int, error) {
	if len(dst) < 3 {
		return 0, ErrFrameTooLarge
	}
	ver := f.Version
	if f.SecurityEnabled && ver == 0 {
		ver = 1 // IEEE 802.15.4-2006 required for Aux Security Header
	}

	var fcf uint16
	fcf |= uint16(f.Type & 0x07)
	if f.SecurityEnabled {
		fcf |= 1 << 3
	}
	if f.FramePending {
		fcf |= 1 << 4
	}
	if f.AckRequest {
		fcf |= 1 << 5
	}
	panComp := f.PANIDCompression
	if f.DstMode != AddrNone && f.SrcMode != AddrNone && f.DstPANID == f.SrcPANID {
		panComp = true
	}
	if panComp {
		fcf |= 1 << 6
	}
	fcf |= uint16(f.DstMode&0x03) << 10
	fcf |= uint16(ver&0x03) << 12
	fcf |= uint16(f.SrcMode&0x03) << 14

	binary.LittleEndian.PutUint16(dst[0:2], fcf)
	dst[2] = f.Seq
	p := 3

	if f.DstMode != AddrNone {
		if p+2 > len(dst) {
			return 0, ErrFrameTooLarge
		}
		binary.LittleEndian.PutUint16(dst[p:p+2], f.DstPANID)
		p += 2
		switch f.DstMode {
		case AddrShort:
			if p+2 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			binary.LittleEndian.PutUint16(dst[p:p+2], f.DstShort)
			p += 2
		case AddrExtended:
			if p+8 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			putReversed8(dst[p:p+8], f.DstExt)
			p += 8
		}
	}

	if f.SrcMode != AddrNone {
		if !panComp || f.DstMode == AddrNone {
			if p+2 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			binary.LittleEndian.PutUint16(dst[p:p+2], f.SrcPANID)
			p += 2
		}
		switch f.SrcMode {
		case AddrShort:
			if p+2 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			binary.LittleEndian.PutUint16(dst[p:p+2], f.SrcShort)
			p += 2
		case AddrExtended:
			if p+8 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			putReversed8(dst[p:p+8], f.SrcExt)
			p += 8
		}
	}

	if f.SecurityEnabled {
		if p+5 > len(dst) {
			return 0, ErrFrameTooLarge
		}
		sc := byte(f.AuxSec.Level&0x07) | (byte(f.AuxSec.KeyIDMode&0x03) << 3)
		dst[p] = sc
		binary.LittleEndian.PutUint32(dst[p+1:p+5], f.AuxSec.FrameCounter)
		p += 5
		switch f.AuxSec.KeyIDMode {
		case KeyIDImplicit:
		case KeyIDIndex:
			if p+1 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			dst[p] = f.AuxSec.KeyIndex
			p++
		case KeyIDSource4:
			if p+5 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			copy(dst[p:p+4], f.AuxSec.KeySource[:4])
			dst[p+4] = f.AuxSec.KeyIndex
			p += 5
		case KeyIDSource8:
			if p+9 > len(dst) {
				return 0, ErrFrameTooLarge
			}
			copy(dst[p:p+8], f.AuxSec.KeySource[:8])
			dst[p+8] = f.AuxSec.KeyIndex
			p += 9
		}
	}
	return p, nil
}

// EncodeFrame serializes an unencrypted (or pre-encrypted) IEEE 802.15.4 MAC frame into dst.
func EncodeFrame(f *Frame, dst []byte) (int, error) {
	hdrLen, err := EncodeHeader(f, dst)
	if err != nil {
		return 0, err
	}
	if hdrLen+len(f.Payload) > MaxMACFrameLen || hdrLen+len(f.Payload) > len(dst) {
		return 0, ErrFrameTooLarge
	}
	copy(dst[hdrLen:], f.Payload)
	return hdrLen + len(f.Payload), nil
}

// EncodeSecuredFrame serializes f and applies IEEE 802.15.4-2006/2015 AES-128-CCM*
// MAC security using key and srcExtEUI64 into dst.
func EncodeSecuredFrame(f *Frame, key [16]byte, srcExtEUI64 [8]byte, dst []byte) (int, error) {
	cp := *f
	cp.SecurityEnabled = true
	hdrLen, err := EncodeHeader(&cp, dst)
	if err != nil {
		return 0, err
	}
	tagSize, encrypt := securityParams(cp.AuxSec.Level)
	if hdrLen+len(cp.Payload)+tagSize > MaxMACFrameLen || hdrLen+len(cp.Payload)+tagSize > len(dst) {
		return 0, ErrFrameTooLarge
	}
	if cp.AuxSec.Level == SecNone {
		copy(dst[hdrLen:], cp.Payload)
		return hdrLen + len(cp.Payload), nil
	}

	// Note: For MAC Command frames, IEEE 802.15.4-2006 §7.5.8.2.1 places the
	// 1-byte Command Frame Identifier in AAD (a = MHR || CommandID, m = CommandPayload).
	aadEnd := hdrLen
	plain := cp.Payload
	if cp.Type == FrameMACCommand && len(cp.Payload) >= 1 {
		dst[hdrLen] = cp.Payload[0]
		aadEnd = hdrLen + 1
		plain = cp.Payload[1:]
	}

	nonce := BuildCCMNonce(srcExtEUI64, cp.AuxSec.FrameCounter, cp.AuxSec.Level)
	secOut, err := ccmStarEncrypt(key, nonce, dst[:aadEnd], plain, tagSize, encrypt, dst[aadEnd:])
	if err != nil {
		return 0, err
	}
	return aadEnd + len(secOut), nil
}

// DecodeFrame parses a raw PSDU (without the 2-byte FCS) into out. If the frame
// has SecurityEnabled set, out.Payload contains the raw secured payload+MIC bytes
// until AuthenticateAndDecryptFrame is called (or use DecodeSecuredFrame).
func DecodeFrame(src []byte, out *Frame) (hdrLen int, err error) {
	if len(src) < 3 {
		return 0, ErrMalformedFrame
	}
	fcf := binary.LittleEndian.Uint16(src[0:2])
	*out = Frame{
		Type:             FrameType(fcf & 0x07),
		SecurityEnabled:  (fcf & (1 << 3)) != 0,
		FramePending:     (fcf & (1 << 4)) != 0,
		AckRequest:       (fcf & (1 << 5)) != 0,
		PANIDCompression: (fcf & (1 << 6)) != 0,
		DstMode:          AddrMode((fcf >> 10) & 0x03),
		Version:          uint8((fcf >> 12) & 0x03),
		SrcMode:          AddrMode((fcf >> 14) & 0x03),
		Seq:              src[2],
	}
	if out.Type == FrameAck {
		out.Payload = src[3:]
		return 3, nil
	}

	p := 3
	if out.DstMode != AddrNone {
		if p+2 > len(src) {
			return 0, ErrMalformedFrame
		}
		out.DstPANID = binary.LittleEndian.Uint16(src[p : p+2])
		p += 2
		switch out.DstMode {
		case AddrShort:
			if p+2 > len(src) {
				return 0, ErrMalformedFrame
			}
			out.DstShort = binary.LittleEndian.Uint16(src[p : p+2])
			p += 2
		case AddrExtended:
			if p+8 > len(src) {
				return 0, ErrMalformedFrame
			}
			out.DstExt = getReversed8(src[p : p+8])
			p += 8
		default:
			return 0, ErrMalformedFrame
		}
	}

	if out.SrcMode != AddrNone {
		if out.PANIDCompression && out.DstMode != AddrNone {
			out.SrcPANID = out.DstPANID
		} else {
			if p+2 > len(src) {
				return 0, ErrMalformedFrame
			}
			out.SrcPANID = binary.LittleEndian.Uint16(src[p : p+2])
			p += 2
		}
		switch out.SrcMode {
		case AddrShort:
			if p+2 > len(src) {
				return 0, ErrMalformedFrame
			}
			out.SrcShort = binary.LittleEndian.Uint16(src[p : p+2])
			p += 2
		case AddrExtended:
			if p+8 > len(src) {
				return 0, ErrMalformedFrame
			}
			out.SrcExt = getReversed8(src[p : p+8])
			p += 8
		default:
			return 0, ErrMalformedFrame
		}
	}

	if out.SecurityEnabled {
		if p+5 > len(src) {
			return 0, ErrMalformedFrame
		}
		sc := src[p]
		out.AuxSec.Level = SecurityLevel(sc & 0x07)
		out.AuxSec.KeyIDMode = KeyIDMode((sc >> 3) & 0x03)
		out.AuxSec.FrameCounter = binary.LittleEndian.Uint32(src[p+1 : p+5])
		p += 5
		switch out.AuxSec.KeyIDMode {
		case KeyIDImplicit:
		case KeyIDIndex:
			if p+1 > len(src) {
				return 0, ErrMalformedFrame
			}
			out.AuxSec.KeyIndex = src[p]
			p++
		case KeyIDSource4:
			if p+5 > len(src) {
				return 0, ErrMalformedFrame
			}
			copy(out.AuxSec.KeySource[:4], src[p:p+4])
			out.AuxSec.KeyIndex = src[p+4]
			p += 5
		case KeyIDSource8:
			if p+9 > len(src) {
				return 0, ErrMalformedFrame
			}
			copy(out.AuxSec.KeySource[:8], src[p:p+8])
			out.AuxSec.KeyIndex = src[p+8]
			p += 9
		}
	}

	out.Payload = src[p:]
	return p, nil
}

// DecodeSecuredFrame parses and authenticates/decrypts a CCM*-secured IEEE 802.15.4
// MAC frame using key and srcExtEUI64 (if the frame uses extended source addressing,
// pass [8]byte{} to use out.SrcExt automatically).
func DecodeSecuredFrame(raw []byte, key [16]byte, srcExtEUI64 [8]byte, out *Frame) error {
	hdrLen, err := DecodeFrame(raw, out)
	if err != nil {
		return err
	}
	if !out.SecurityEnabled || out.AuxSec.Level == SecNone {
		return nil
	}
	if srcExtEUI64 == ([8]byte{}) && out.SrcMode == AddrExtended {
		srcExtEUI64 = out.SrcExt
	}
	tagSize, encrypted := securityParams(out.AuxSec.Level)
	aadEnd := hdrLen
	cipherPart := raw[hdrLen:]
	var cmdPrefix byte
	hasCmdPrefix := false
	if out.Type == FrameMACCommand {
		if len(cipherPart) < 1+tagSize {
			return ErrMalformedFrame
		}
		cmdPrefix = cipherPart[0]
		hasCmdPrefix = true
		aadEnd = hdrLen + 1
		cipherPart = raw[aadEnd:]
	}

	nonce := BuildCCMNonce(srcExtEUI64, out.AuxSec.FrameCounter, out.AuxSec.Level)
	plainBuf := make([]byte, len(cipherPart))
	dec, err := ccmStarDecrypt(key, nonce, raw[:aadEnd], cipherPart, tagSize, encrypted, plainBuf)
	if err != nil {
		return err
	}
	if hasCmdPrefix {
		full := make([]byte, 1+len(dec))
		full[0] = cmdPrefix
		copy(full[1:], dec)
		out.Payload = full
	} else {
		out.Payload = dec
	}
	return nil
}
