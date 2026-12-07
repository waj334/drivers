//go:build !nrf52840

package ieee802154

import (
	"crypto/aes"
)

func aesEncrypt16(key, in [16]byte) ([16]byte, error) {
	var out [16]byte
	c, err := aes.NewCipher(key[:])
	if err != nil {
		return out, err
	}
	c.Encrypt(out[:], in[:])
	return out, nil
}

func ccmStarMAC(key [16]byte, nonce [13]byte, aad, plain []byte, tagSize int) ([16]byte, error) {
	var mac, blk [16]byte
	const L = 2 // 15 - 13
	var flags byte
	if len(aad) > 0 {
		flags |= 1 << 6
	}
	if tagSize > 0 {
		flags |= byte(((tagSize-2)/2)&0x7) << 3
	}
	flags |= byte(L - 1)

	blk[0] = flags
	copy(blk[1:14], nonce[:])
	blk[14] = byte(len(plain) >> 8)
	blk[15] = byte(len(plain))

	var err error
	mac, err = aesEncrypt16(key, blk)
	if err != nil {
		return mac, err
	}

	if len(aad) > 0 {
		for i := range blk {
			blk[i] = 0
		}
		blk[0] = byte(len(aad) >> 8)
		blk[1] = byte(len(aad))
		pos := 2
		off := 0
		for off < len(aad) {
			take := 16 - pos
			if rem := len(aad) - off; rem < take {
				take = rem
			}
			copy(blk[pos:pos+take], aad[off:off+take])
			off += take
			pos += take
			if pos == 16 || off == len(aad) {
				for j := 0; j < 16; j++ {
					blk[j] ^= mac[j]
				}
				mac, err = aesEncrypt16(key, blk)
				if err != nil {
					return mac, err
				}
				for j := range blk {
					blk[j] = 0
				}
				pos = 0
			}
		}
	}

	for off := 0; off < len(plain); off += 16 {
		for j := range blk {
			blk[j] = 0
		}
		chunk := len(plain) - off
		if chunk > 16 {
			chunk = 16
		}
		copy(blk[:chunk], plain[off:off+chunk])
		for j := 0; j < 16; j++ {
			blk[j] ^= mac[j]
		}
		mac, err = aesEncrypt16(key, blk)
		if err != nil {
			return mac, err
		}
	}
	return mac, nil
}

func ccmStarCTR(key [16]byte, nonce [13]byte, counter uint16) ([16]byte, error) {
	var a [16]byte
	a[0] = 0x01 // L-1 = 1
	copy(a[1:14], nonce[:])
	a[14] = byte(counter >> 8)
	a[15] = byte(counter)
	return aesEncrypt16(key, a)
}

func ccmStarEncrypt(key [16]byte, nonce [13]byte, aad, plain []byte, tagSize int, encrypt bool, dst []byte) ([]byte, error) {
	if !encrypt {
		// MIC-only CCM*: authenticate hdr||payload as AAD, leave payload unencrypted.
		if len(dst) < len(plain)+tagSize {
			return nil, ErrFrameTooLarge
		}
		fullAAD := make([]byte, len(aad)+len(plain))
		copy(fullAAD, aad)
		copy(fullAAD[len(aad):], plain)
		mac, err := ccmStarMAC(key, nonce, fullAAD, nil, tagSize)
		if err != nil {
			return nil, err
		}
		s0, err := ccmStarCTR(key, nonce, 0)
		if err != nil {
			return nil, err
		}
		copy(dst[:len(plain)], plain)
		for j := 0; j < tagSize; j++ {
			dst[len(plain)+j] = mac[j] ^ s0[j]
		}
		return dst[:len(plain)+tagSize], nil
	}

	if len(dst) < len(plain)+tagSize {
		return nil, ErrFrameTooLarge
	}
	var mac, s0 [16]byte
	var err error
	if tagSize > 0 {
		mac, err = ccmStarMAC(key, nonce, aad, plain, tagSize)
		if err != nil {
			return nil, err
		}
		s0, err = ccmStarCTR(key, nonce, 0)
		if err != nil {
			return nil, err
		}
	}
	for off := 0; off < len(plain); off += 16 {
		ks, kErr := ccmStarCTR(key, nonce, uint16(off/16+1))
		if kErr != nil {
			return nil, kErr
		}
		chunk := len(plain) - off
		if chunk > 16 {
			chunk = 16
		}
		for j := 0; j < chunk; j++ {
			dst[off+j] = plain[off+j] ^ ks[j]
		}
	}
	for j := 0; j < tagSize; j++ {
		dst[len(plain)+j] = mac[j] ^ s0[j]
	}
	return dst[:len(plain)+tagSize], nil
}

func ccmStarDecrypt(key [16]byte, nonce [13]byte, aad, cipherAndTag []byte, tagSize int, encrypted bool, dst []byte) ([]byte, error) {
	if len(cipherAndTag) < tagSize {
		return nil, ErrMalformedFrame
	}
	cLen := len(cipherAndTag) - tagSize
	if len(dst) < cLen {
		return nil, ErrFrameTooLarge
	}
	var rxTag [16]byte
	copy(rxTag[:tagSize], cipherAndTag[cLen:])

	if !encrypted {
		copy(dst[:cLen], cipherAndTag[:cLen])
		if tagSize > 0 {
			fullAAD := make([]byte, len(aad)+cLen)
			copy(fullAAD, aad)
			copy(fullAAD[len(aad):], dst[:cLen])
			mac, err := ccmStarMAC(key, nonce, fullAAD, nil, tagSize)
			if err != nil {
				return nil, err
			}
			s0, err := ccmStarCTR(key, nonce, 0)
			if err != nil {
				return nil, err
			}
			var diff byte
			for j := 0; j < tagSize; j++ {
				diff |= (mac[j] ^ s0[j]) ^ rxTag[j]
			}
			if diff != 0 {
				return nil, ErrSecurityFailed
			}
		}
		return dst[:cLen], nil
	}

	for off := 0; off < cLen; off += 16 {
		ks, kErr := ccmStarCTR(key, nonce, uint16(off/16+1))
		if kErr != nil {
			return nil, kErr
		}
		chunk := cLen - off
		if chunk > 16 {
			chunk = 16
		}
		for j := 0; j < chunk; j++ {
			dst[off+j] = cipherAndTag[off+j] ^ ks[j]
		}
	}
	if tagSize > 0 {
		mac, err := ccmStarMAC(key, nonce, aad, dst[:cLen], tagSize)
		if err != nil {
			return nil, err
		}
		s0, err := ccmStarCTR(key, nonce, 0)
		if err != nil {
			return nil, err
		}
		var diff byte
		for j := 0; j < tagSize; j++ {
			diff |= (mac[j] ^ s0[j]) ^ rxTag[j]
		}
		if diff != 0 {
			for j := 0; j < cLen; j++ {
				dst[j] = 0
			}
			return nil, ErrSecurityFailed
		}
	}
	return dst[:cLen], nil
}
