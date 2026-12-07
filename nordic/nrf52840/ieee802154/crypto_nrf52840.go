//go:build nrf52840

package ieee802154

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
)

func ccmStarEncrypt(key [16]byte, nonce [13]byte, aad, plain []byte, tagSize int, encrypt bool, dst []byte) ([]byte, error) {
	if !encrypt {
		if len(dst) < len(plain)+tagSize {
			return nil, ErrFrameTooLarge
		}
		var fullAAD [MaxPSDUSize]byte
		if len(aad)+len(plain) > len(fullAAD) {
			return nil, ErrFrameTooLarge
		}
		copy(fullAAD[:len(aad)], aad)
		copy(fullAAD[len(aad):], plain)
		var tagBuf [16]byte
		tagOut, err := crypto.CCMEncrypt(key, nonce[:], fullAAD[:len(aad)+len(plain)], nil, tagSize, tagBuf[:])
		if err != nil {
			return nil, err
		}
		copy(dst[:len(plain)], plain)
		copy(dst[len(plain):len(plain)+tagSize], tagOut)
		return dst[:len(plain)+tagSize], nil
	}
	return crypto.CCMEncrypt(key, nonce[:], aad, plain, tagSize, dst)
}

func ccmStarDecrypt(key [16]byte, nonce [13]byte, aad, cipherAndTag []byte, tagSize int, encrypted bool, dst []byte) ([]byte, error) {
	if !encrypted {
		if len(cipherAndTag) < tagSize {
			return nil, ErrMalformedFrame
		}
		cLen := len(cipherAndTag) - tagSize
		if len(dst) < cLen {
			return nil, ErrFrameTooLarge
		}
		var fullAAD [MaxPSDUSize]byte
		if len(aad)+cLen > len(fullAAD) {
			return nil, ErrFrameTooLarge
		}
		copy(fullAAD[:len(aad)], aad)
		copy(fullAAD[len(aad):], cipherAndTag[:cLen])
		var dummy [16]byte
		if _, err := crypto.CCMDecrypt(key, nonce[:], fullAAD[:len(aad)+cLen], cipherAndTag[cLen:], tagSize, dummy[:]); err != nil {
			return nil, ErrSecurityFailed
		}
		copy(dst[:cLen], cipherAndTag[:cLen])
		return dst[:cLen], nil
	}
	out, err := crypto.CCMDecrypt(key, nonce[:], aad, cipherAndTag, tagSize, dst)
	if err == crypto.ErrAuthFailed {
		return nil, ErrSecurityFailed
	}
	return out, err
}
