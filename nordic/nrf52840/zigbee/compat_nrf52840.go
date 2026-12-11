//go:build nrf52840

package zigbee

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	pzigbee "pkg.si-go.dev/drivers/protocol/zigbee"
)

// AESMMO computes the Zigbee AES-MMO hash with the NRF_ECB engine.
//
// Deprecated: use protocol/zigbee.AESMMO with crypto.ECB{}.
func AESMMO(msg []byte) ([16]byte, error) { return pzigbee.AESMMO(crypto.ECB{}, msg) }

// KeyHash computes the Zigbee keyed hash with the NRF_ECB engine.
//
// Deprecated: use protocol/zigbee.KeyHash with crypto.ECB{}.
func KeyHash(key [16]byte, input byte) ([16]byte, error) {
	return pzigbee.KeyHash(crypto.ECB{}, key, input)
}

// EncodeNWKFrame encodes and secures a NWK frame with the NRF_ECB engine.
//
// Deprecated: use protocol/zigbee.EncodeNWKFrame with crypto.ECB{}.
func EncodeNWKFrame(f *NWKFrame, networkKey [16]byte, dst []byte) (int, error) {
	return pzigbee.EncodeNWKFrame(crypto.ECB{}, f, networkKey, dst)
}

// DecodeNWKFrame parses and authenticates a NWK frame with the NRF_ECB engine.
//
// Deprecated: use protocol/zigbee.DecodeNWKFrame with crypto.ECB{}.
func DecodeNWKFrame(raw []byte, networkKey [16]byte) (NWKFrame, error) {
	return pzigbee.DecodeNWKFrame(crypto.ECB{}, raw, networkKey)
}
