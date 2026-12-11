//go:build nrf52840

package ieee802154

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	pieee "pkg.si-go.dev/drivers/protocol/ieee802154"
)

// Device implements both the portable link contract and the legacy one.
var (
	_ pieee.Link = (*Device)(nil)
	_ Link       = (*Device)(nil)
)

// EncodeSecuredFrame applies CCM* security with the NRF_ECB engine.
//
// Deprecated: use protocol/ieee802154.EncodeSecuredFrame with crypto.ECB{}.
func EncodeSecuredFrame(f *Frame, key [16]byte, srcExtEUI64 [8]byte, dst []byte) (int, error) {
	return pieee.EncodeSecuredFrame(crypto.ECB{}, f, key, srcExtEUI64, dst)
}

// DecodeSecuredFrame verifies and decrypts a CCM* frame with the NRF_ECB engine.
//
// Deprecated: use protocol/ieee802154.DecodeSecuredFrame with crypto.ECB{}.
func DecodeSecuredFrame(raw []byte, key [16]byte, srcExtEUI64 [8]byte, out *Frame) error {
	return pieee.DecodeSecuredFrame(crypto.ECB{}, raw, key, srcExtEUI64, out)
}
