//go:build nrf52840

package zigbee

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
)

func zbAESBlock(key, plain [16]byte) ([16]byte, error) {
	return crypto.EncryptBlock(key, plain)
}

func zbCCMEncrypt4(key [16]byte, nonce [13]byte, aad, plain, dst []byte) ([]byte, error) {
	return crypto.CCMEncrypt(key, nonce[:], aad, plain, 4, dst)
}

func zbCCMDecrypt4(key [16]byte, nonce [13]byte, aad, cipherAndTag, dst []byte) ([]byte, error) {
	out, err := crypto.CCMDecrypt(key, nonce[:], aad, cipherAndTag, 4, dst)
	if err == crypto.ErrAuthFailed {
		return nil, ErrAuthFailed
	}
	return out, err
}
