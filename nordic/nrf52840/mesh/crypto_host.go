//go:build !nrf52840

package mesh

import (
	"crypto/aes"
	"errors"
)

var errCryptoParam = errors.New("mesh: invalid crypto parameter")

func aesEncryptBlock(key, plain [16]byte) ([16]byte, error) {
	var out [16]byte
	c, err := aes.NewCipher(key[:])
	if err != nil {
		return out, err
	}
	c.Encrypt(out[:], plain[:])
	return out, nil
}

func shiftLeftOneBit(in [16]byte) (out [16]byte) {
	var carry byte
	for i := 15; i >= 0; i-- {
		nextCarry := in[i] >> 7
		out[i] = (in[i] << 1) | carry
		carry = nextCarry
	}
	return out
}

func aesCMAC(key [16]byte, msg []byte) ([16]byte, error) {
	var zero [16]byte
	L, err := aesEncryptBlock(key, zero)
	if err != nil {
		return zero, err
	}
	K1 := shiftLeftOneBit(L)
	if L[0]&0x80 != 0 {
		K1[15] ^= 0x87
	}
	K2 := shiftLeftOneBit(K1)
	if K1[0]&0x80 != 0 {
		K2[15] ^= 0x87
	}

	nBlocks := (len(msg) + 15) / 16
	complete := len(msg) > 0 && (len(msg)%16 == 0)
	if nBlocks == 0 {
		nBlocks = 1
		complete = false
	}

	var X, block [16]byte
	for i := 0; i < nBlocks-1; i++ {
		for j := 0; j < 16; j++ {
			block[j] = X[j] ^ msg[i*16+j]
		}
		X, err = aesEncryptBlock(key, block)
		if err != nil {
			return zero, err
		}
	}

	lastOff := (nBlocks - 1) * 16
	var last [16]byte
	if complete {
		copy(last[:], msg[lastOff:lastOff+16])
		for j := 0; j < 16; j++ {
			last[j] ^= K1[j]
		}
	} else {
		rem := len(msg) - lastOff
		if rem > 0 {
			copy(last[:rem], msg[lastOff:])
		}
		last[rem] = 0x80
		for j := 0; j < 16; j++ {
			last[j] ^= K2[j]
		}
	}

	for j := 0; j < 16; j++ {
		block[j] = X[j] ^ last[j]
	}
	return aesEncryptBlock(key, block)
}

func hostCCMCBCMAC(key [16]byte, nonce, aad, plain []byte, tagSize int) ([16]byte, error) {
	var mac, block [16]byte
	L := 15 - len(nonce)
	var flags byte
	if len(aad) > 0 {
		flags |= 1 << 6
	}
	if tagSize > 0 {
		flags |= byte(((tagSize-2)/2)&0x7) << 3
	}
	flags |= byte((L - 1) & 0x7)

	block[0] = flags
	copy(block[1:1+len(nonce)], nonce)
	mLen := len(plain)
	for i := 0; i < L; i++ {
		block[15-i] = byte(mLen >> uint(i*8))
	}

	var err error
	mac, err = aesEncryptBlock(key, block)
	if err != nil {
		return mac, err
	}

	if len(aad) > 0 {
		for j := range block {
			block[j] = 0
		}
		block[0] = byte(len(aad) >> 8)
		block[1] = byte(len(aad))
		pos := 2
		aadOff := 0
		for aadOff < len(aad) {
			take := 16 - pos
			if rem := len(aad) - aadOff; rem < take {
				take = rem
			}
			copy(block[pos:pos+take], aad[aadOff:aadOff+take])
			aadOff += take
			pos += take
			if pos == 16 || aadOff == len(aad) {
				for j := 0; j < 16; j++ {
					block[j] ^= mac[j]
				}
				mac, err = aesEncryptBlock(key, block)
				if err != nil {
					return mac, err
				}
				for j := range block {
					block[j] = 0
				}
				pos = 0
			}
		}
	}

	for off := 0; off < len(plain); off += 16 {
		for j := range block {
			block[j] = 0
		}
		chunk := len(plain) - off
		if chunk > 16 {
			chunk = 16
		}
		copy(block[:chunk], plain[off:off+chunk])
		for j := 0; j < 16; j++ {
			block[j] ^= mac[j]
		}
		mac, err = aesEncryptBlock(key, block)
		if err != nil {
			return mac, err
		}
	}
	return mac, nil
}

func hostCCMCTR(key [16]byte, nonce []byte, counter uint32) ([16]byte, error) {
	L := 15 - len(nonce)
	var a [16]byte
	a[0] = byte((L - 1) & 0x7)
	copy(a[1:1+len(nonce)], nonce)
	for i := 0; i < L && i < 4; i++ {
		a[15-i] = byte(counter >> uint(i*8))
	}
	return aesEncryptBlock(key, a)
}

func aesCCMEncrypt(key [16]byte, nonce, aad, plain []byte, tagSize int, dst []byte) ([]byte, error) {
	if len(nonce) != 13 || (tagSize != 4 && tagSize != 8) || len(dst) < len(plain)+tagSize {
		return nil, errCryptoParam
	}
	mac, err := hostCCMCBCMAC(key, nonce, aad, plain, tagSize)
	if err != nil {
		return nil, err
	}
	s0, err := hostCCMCTR(key, nonce, 0)
	if err != nil {
		return nil, err
	}
	for off := 0; off < len(plain); off += 16 {
		ks, kErr := hostCCMCTR(key, nonce, uint32(off/16+1))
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

func aesCCMDecrypt(key [16]byte, nonce, aad, cipherAndTag []byte, tagSize int, dst []byte) ([]byte, error) {
	if len(nonce) != 13 || (tagSize != 4 && tagSize != 8) || len(cipherAndTag) < tagSize {
		return nil, errCryptoParam
	}
	cLen := len(cipherAndTag) - tagSize
	if len(dst) < cLen {
		return nil, errCryptoParam
	}
	var rxTag [8]byte
	copy(rxTag[:tagSize], cipherAndTag[cLen:])

	for off := 0; off < cLen; off += 16 {
		ks, kErr := hostCCMCTR(key, nonce, uint32(off/16+1))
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

	mac, err := hostCCMCBCMAC(key, nonce, aad, dst[:cLen], tagSize)
	if err != nil {
		return nil, err
	}
	s0, err := hostCCMCTR(key, nonce, 0)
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
		return nil, ErrMICMismatch
	}
	return dst[:cLen], nil
}
