package ieee802154

import (
	"encoding/binary"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// securityParams returns the MIC length and whether the payload is
// encrypted for a CCM* security level.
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

// EncodeSecuredFrame serializes f and applies IEEE 802.15.4-2006/2015
// AES-128-CCM* MAC security using key and srcExtEUI64 into dst. The block
// cipher b performs the AES operations.
func EncodeSecuredFrame[B aes.Block](b B, f *Frame, key [16]byte, srcExtEUI64 [8]byte, dst []byte) (int, error) {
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
	secOut, err := ccmStarSeal(b, key, nonce, dst[:aadEnd], plain, tagSize, encrypt, dst[aadEnd:])
	if err != nil {
		return 0, err
	}
	return aadEnd + len(secOut), nil
}

// DecodeSecuredFrame parses and authenticates/decrypts a CCM*-secured IEEE 802.15.4
// MAC frame using key and srcExtEUI64 (if the frame uses extended source addressing,
// pass [8]byte{} to use out.SrcExt automatically). The block cipher b performs
// the AES operations. out.Payload is newly allocated.
func DecodeSecuredFrame[B aes.Block](b B, raw []byte, key [16]byte, srcExtEUI64 [8]byte, out *Frame) error {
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
	dec, err := ccmStarOpen(b, key, nonce, raw[:aadEnd], cipherPart, tagSize, encrypted, plainBuf)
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

// ccmStarSeal applies CCM* to one frame. For MIC-only levels the payload is
// authenticated as part of the AAD and copied in the clear; for SecEnc the
// tag size is zero.
func ccmStarSeal[B aes.Block](b B, key [16]byte, nonce [13]byte, aad, plain []byte, tagSize int, encrypt bool, dst []byte) ([]byte, error) {
	if len(dst) < len(plain)+tagSize {
		return nil, ErrFrameTooLarge
	}
	if encrypt {
		return aes.CCMSeal(b, key, nonce[:], aad, plain, tagSize, dst)
	}
	var fullAAD [MaxPSDUSize]byte
	if len(aad)+len(plain) > len(fullAAD) {
		return nil, ErrFrameTooLarge
	}
	copy(fullAAD[:], aad)
	copy(fullAAD[len(aad):], plain)
	var tagBuf [16]byte
	tag, err := aes.CCMSeal(b, key, nonce[:], fullAAD[:len(aad)+len(plain)], nil, tagSize, tagBuf[:])
	if err != nil {
		return nil, err
	}
	copy(dst, plain)
	copy(dst[len(plain):], tag)
	return dst[:len(plain)+tagSize], nil
}

// ccmStarOpen reverses ccmStarSeal. An authentication failure returns
// ErrSecurityFailed.
func ccmStarOpen[B aes.Block](b B, key [16]byte, nonce [13]byte, aad, cipherAndTag []byte, tagSize int, encrypted bool, dst []byte) ([]byte, error) {
	if len(cipherAndTag) < tagSize {
		return nil, ErrMalformedFrame
	}
	cLen := len(cipherAndTag) - tagSize
	if len(dst) < cLen {
		return nil, ErrFrameTooLarge
	}
	if encrypted {
		out, err := aes.CCMOpen(b, key, nonce[:], aad, cipherAndTag, tagSize, dst)
		if err == aes.ErrAuthFailed {
			return nil, ErrSecurityFailed
		}
		return out, err
	}
	var fullAAD [MaxPSDUSize]byte
	if len(aad)+cLen > len(fullAAD) {
		return nil, ErrFrameTooLarge
	}
	copy(fullAAD[:], aad)
	copy(fullAAD[len(aad):], cipherAndTag[:cLen])
	var none [1]byte
	if _, err := aes.CCMOpen(b, key, nonce[:], fullAAD[:len(aad)+cLen], cipherAndTag[cLen:], tagSize, none[:0]); err != nil {
		if err == aes.ErrAuthFailed {
			return nil, ErrSecurityFailed
		}
		return nil, err
	}
	copy(dst, cipherAndTag[:cLen])
	return dst[:cLen], nil
}
