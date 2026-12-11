//go:build nrf52840

package thread

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	pthread "pkg.si-go.dev/drivers/protocol/thread"
)

// EncodeMLEMessage encrypts an MLE message with the NRF_ECB engine.
//
// Deprecated: use protocol/thread.EncodeMLEMessage with crypto.ECB{}.
func EncodeMLEMessage(msg *MLEMessage, mleKey [16]byte, srcIP, dstIP [16]byte, dst []byte) (int, error) {
	return pthread.EncodeMLEMessage(crypto.ECB{}, msg, mleKey, srcIP, dstIP, dst)
}

// DecodeMLEMessage authenticates and decrypts an MLE message with the NRF_ECB engine.
//
// Deprecated: use protocol/thread.DecodeMLEMessage with crypto.ECB{}.
func DecodeMLEMessage(udpPayload []byte, mleKey [16]byte, srcIP, dstIP [16]byte) (MLEMessage, error) {
	return pthread.DecodeMLEMessage(crypto.ECB{}, udpPayload, mleKey, srcIP, dstIP)
}
