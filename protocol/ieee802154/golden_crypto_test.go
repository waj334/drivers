package ieee802154

import "pkg.si-go.dev/chip/core/hal/aes"

func goldenEncodeSecured(f *Frame, key [16]byte, src [8]byte, dst []byte) (int, error) {
	return EncodeSecuredFrame(aes.Software{}, f, key, src, dst)
}
