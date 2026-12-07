//go:build nrf52840

package mesh

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
)

func aesEncryptBlock(key, plain [16]byte) ([16]byte, error) {
	return crypto.EncryptBlock(key, plain)
}

func aesCMAC(key [16]byte, msg []byte) ([16]byte, error) {
	return crypto.AESCMAC(key, msg)
}

func aesCCMEncrypt(key [16]byte, nonce, aad, plain []byte, tagSize int, dst []byte) ([]byte, error) {
	return crypto.CCMEncrypt(key, nonce, aad, plain, tagSize, dst)
}

func aesCCMDecrypt(key [16]byte, nonce, aad, cipherAndTag []byte, tagSize int, dst []byte) ([]byte, error) {
	out, err := crypto.CCMDecrypt(key, nonce, aad, cipherAndTag, tagSize, dst)
	if err == crypto.ErrAuthFailed {
		return nil, ErrMICMismatch
	}
	return out, err
}
