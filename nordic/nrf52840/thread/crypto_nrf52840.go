//go:build nrf52840

package thread

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
)

func threadCCMEncrypt4(key [16]byte, nonce [13]byte, aad, plain, dst []byte) ([]byte, error) {
	return crypto.CCMEncrypt(key, nonce[:], aad, plain, 4, dst)
}

func threadCCMDecrypt4(key [16]byte, nonce [13]byte, aad, cipherAndTag, dst []byte) ([]byte, error) {
	out, err := crypto.CCMDecrypt(key, nonce[:], aad, cipherAndTag, 4, dst)
	if err == crypto.ErrAuthFailed {
		return nil, ErrAuthFailed
	}
	return out, err
}
