package mesh

import "pkg.si-go.dev/chip/core/hal/aes"

func goldenDeriveNetworkKeys(k [16]byte) (NetworkKeys, error) {
	return DeriveNetworkKeys(aes.Software{}, k)
}

func goldenEncryptNetworkPDU(keys *NetworkKeys, iv uint32, pdu *NetworkPDU, dst []byte) ([]byte, error) {
	return EncryptNetworkPDU(aes.Software{}, keys, iv, pdu, dst)
}

func goldenBuildBeacon(keys *NetworkKeys, kr, ivu bool, iv uint32, dst []byte) ([]byte, error) {
	return BuildSecureNetworkBeacon(aes.Software{}, keys, kr, ivu, iv, dst)
}

func goldenNewNode(b *memBearer) *Node[*memBearer, aes.Software] { return NewNode(b, aes.Software{}) }

func newLockingNode(b *lockingBearer) *Node[*lockingBearer, aes.Software] {
	return NewNode(b, aes.Software{})
}
