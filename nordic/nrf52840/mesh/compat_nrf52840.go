//go:build nrf52840

package mesh

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	pmesh "pkg.si-go.dev/drivers/protocol/bluetooth/mesh"
)

// NewNode constructs a Bluetooth Mesh node on bearer that runs its AES
// operations on the NRF_ECB engine.
func NewNode(bearer *RadioBearer) *Node { return pmesh.NewNode(bearer, crypto.ECB{}) }

// Deprecated: use protocol/bluetooth/mesh.S1 with crypto.ECB{}.
func S1(m []byte) ([16]byte, error) { return pmesh.S1(crypto.ECB{}, m) }

// Deprecated: use protocol/bluetooth/mesh.K1 with crypto.ECB{}.
func K1(n []byte, salt [16]byte, p []byte) ([16]byte, error) {
	return pmesh.K1(crypto.ECB{}, n, salt, p)
}

// Deprecated: use protocol/bluetooth/mesh.K2 with crypto.ECB{}.
func K2(n [16]byte, p []byte) (nid uint8, encKey [16]byte, privKey [16]byte, err error) {
	return pmesh.K2(crypto.ECB{}, n, p)
}

// Deprecated: use protocol/bluetooth/mesh.K3 with crypto.ECB{}.
func K3(n [16]byte) ([8]byte, error) { return pmesh.K3(crypto.ECB{}, n) }

// Deprecated: use protocol/bluetooth/mesh.K4 with crypto.ECB{}.
func K4(n [16]byte) (uint8, error) { return pmesh.K4(crypto.ECB{}, n) }

// Deprecated: use protocol/bluetooth/mesh.DeriveNetworkKeys with crypto.ECB{}.
func DeriveNetworkKeys(netKey [16]byte) (NetworkKeys, error) {
	return pmesh.DeriveNetworkKeys(crypto.ECB{}, netKey)
}

// Deprecated: use protocol/bluetooth/mesh.EncryptNetworkPDU with crypto.ECB{}.
func EncryptNetworkPDU(keys *NetworkKeys, ivIndex uint32, pdu *NetworkPDU, dst []byte) ([]byte, error) {
	return pmesh.EncryptNetworkPDU(crypto.ECB{}, keys, ivIndex, pdu, dst)
}

// Deprecated: use protocol/bluetooth/mesh.DecryptNetworkPDU with crypto.ECB{}.
func DecryptNetworkPDU(keys *NetworkKeys, currentIVIndex uint32, raw []byte, out *NetworkPDU) (usedIV uint32, err error) {
	return pmesh.DecryptNetworkPDU(crypto.ECB{}, keys, currentIVIndex, raw, out)
}

// Deprecated: use protocol/bluetooth/mesh.BuildSecureNetworkBeacon with crypto.ECB{}.
func BuildSecureNetworkBeacon(keys *NetworkKeys, keyRefresh, ivUpdate bool, ivIndex uint32, dst []byte) ([]byte, error) {
	return pmesh.BuildSecureNetworkBeacon(crypto.ECB{}, keys, keyRefresh, ivUpdate, ivIndex, dst)
}

// Deprecated: use protocol/bluetooth/mesh.VerifySecureNetworkBeacon with crypto.ECB{}.
func VerifySecureNetworkBeacon(keys *NetworkKeys, beacon []byte) (ivIndex uint32, keyRefresh, ivUpdate bool, err error) {
	return pmesh.VerifySecureNetworkBeacon(crypto.ECB{}, keys, beacon)
}
