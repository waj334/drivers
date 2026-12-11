package thread

import "pkg.si-go.dev/chip/core/hal/aes"

func goldenEncodeMLE(msg *MLEMessage, key [16]byte, src, dst [16]byte, out []byte) (int, error) {
	return EncodeMLEMessage(aes.Software{}, msg, key, src, dst, out)
}

func goldenNewNode(link *pipe802154, cfg NetworkConfig) *Node[*pipe802154, aes.Software] {
	return NewNode(link, aes.Software{}, cfg)
}
