package zigbee

import "pkg.si-go.dev/chip/core/hal/aes"

func goldenAESMMO(msg []byte) ([16]byte, error)             { return AESMMO(aes.Software{}, msg) }
func goldenKeyHash(key [16]byte, in byte) ([16]byte, error) { return KeyHash(aes.Software{}, key, in) }

func goldenEncodeNWK(f *NWKFrame, key [16]byte, dst []byte) (int, error) {
	return EncodeNWKFrame(aes.Software{}, f, key, dst)
}

func goldenNewNode(link *zbPipe, cfg NetworkConfig) *Node[*zbPipe, aes.Software] {
	return NewNode(link, aes.Software{}, cfg)
}
