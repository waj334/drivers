//go:build !nrf52840

package thread

import (
	"crypto/aes"
)

func aesBlock(key, plain [16]byte) ([16]byte, error) {
	var out [16]byte
	c, err := aes.NewCipher(key[:])
	if err != nil {
		return out, err
	}
	c.Encrypt(out[:], plain[:])
	return out, nil
}

func mleCCMMAC(key [16]byte, nonce [13]byte, aad, plain []byte) ([16]byte, error) {
	var mac, blk [16]byte
	var flags byte = 0x09 // M'=1 ((4-2)/2 << 3 = 0x08), L'=1 (15-13-1 = 1)
	if len(aad) > 0 {
		flags |= 1 << 6
	}
	blk[0] = flags
	copy(blk[1:14], nonce[:])
	blk[14] = byte(len(plain) >> 8)
	blk[15] = byte(len(plain))

	var err error
	mac, err = aesBlock(key, blk)
	if err != nil {
		return mac, err
	}

	if len(aad) > 0 {
		for i := range blk {
			blk[i] = 0
		}
		blk[0] = byte(len(aad) >> 8)
		blk[1] = byte(len(aad))
		pos, off := 2, 0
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
				mac, err = aesBlock(key, blk)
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
		for i := range blk {
			blk[i] = 0
		}
		chunk := len(plain) - off
		if chunk > 16 {
			chunk = 16
		}
		copy(blk[:chunk], plain[off:off+chunk])
		for j := 0; j < 16; j++ {
			blk[j] ^= mac[j]
		}
		mac, err = aesBlock(key, blk)
		if err != nil {
			return mac, err
		}
	}
	return mac, nil
}

func mleCCMCTR(key [16]byte, nonce [13]byte, ctr uint16) ([16]byte, error) {
	var a [16]byte
	a[0] = 0x01
	copy(a[1:14], nonce[:])
	a[14] = byte(ctr >> 8)
	a[15] = byte(ctr)
	return aesBlock(key, a)
}

func threadCCMEncrypt4(key [16]byte, nonce [13]byte, aad, plain, dst []byte) ([]byte, error) {
	if len(dst) < len(plain)+4 {
		return nil, ErrPacketTooLarge
	}
	mac, err := mleCCMMAC(key, nonce, aad, plain)
	if err != nil {
		return nil, err
	}
	s0, err := mleCCMCTR(key, nonce, 0)
	if err != nil {
		return nil, err
	}
	for off := 0; off < len(plain); off += 16 {
		ks, kErr := mleCCMCTR(key, nonce, uint16(off/16+1))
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
	for j := 0; j < 4; j++ {
		dst[len(plain)+j] = mac[j] ^ s0[j]
	}
	return dst[:len(plain)+4], nil
}

func threadCCMDecrypt4(key [16]byte, nonce [13]byte, aad, cipherAndTag, dst []byte) ([]byte, error) {
	if len(cipherAndTag) < 4 {
		return nil, ErrMalformedPacket
	}
	cLen := len(cipherAndTag) - 4
	if len(dst) < cLen {
		return nil, ErrPacketTooLarge
	}
	var rxTag [4]byte
	copy(rxTag[:], cipherAndTag[cLen:])
	for off := 0; off < cLen; off += 16 {
		ks, kErr := mleCCMCTR(key, nonce, uint16(off/16+1))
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
	mac, err := mleCCMMAC(key, nonce, aad, dst[:cLen])
	if err != nil {
		return nil, err
	}
	s0, err := mleCCMCTR(key, nonce, 0)
	if err != nil {
		return nil, err
	}
	var diff byte
	for j := 0; j < 4; j++ {
		diff |= (mac[j] ^ s0[j]) ^ rxTag[j]
	}
	if diff != 0 {
		return nil, ErrAuthFailed
	}
	return dst[:cLen], nil
}
