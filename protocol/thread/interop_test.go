package thread

import (
	"bytes"
	"encoding/hex"
	"testing"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// The vectors below come from an independent Python implementation of
// OpenThread's tests/scripts/thread-cert/net_crypto.py (HMAC-SHA256 over the
// big-endian key sequence followed by "Thread"; MLE AAD = full source IPv6 ||
// full destination IPv6 || auxiliary security header), using pyca
// cryptography's AES-CCM for the MLE payload.

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOpenThreadKeyDerivation(t *testing.T) {
	nk := [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	for _, v := range []struct {
		seq      uint32
		mle, mac string
	}{
		{0, "5445f4158fd75912175809f8b57a66a4", "de89c53af382b421e0fde5a9bae3bef0"},
		{1, "8f4cd1a27d95c07d12db8974bd615c13", "9be0d1af7bd87350deabcdd07febb9d5"},
		{0x12345678, "39410c3f5b978d8e35e0e61c885cbd86", "7cea13a3b2cb947cf2fbbe3338c23677"},
	} {
		mle, mac := DeriveThreadKeys(nk, v.seq)
		if hex.EncodeToString(mle[:]) != v.mle || hex.EncodeToString(mac[:]) != v.mac {
			t.Errorf("seq %#x: mle %x mac %x, want %s %s", v.seq, mle, mac, v.mle, v.mac)
		}
	}
}

func TestOpenThreadMLESecurity(t *testing.T) {
	nk := [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	mleKey, _ := DeriveThreadKeys(nk, 0)
	var src, dst [16]byte
	copy(src[:], unhex(t, "fe800000000000001022334455667788"))
	copy(dst[:], unhex(t, "ff020000000000000000000000000001"))
	want := unhex(t, "001507000000000000000138efa43ea9263ebbae04a069cd3d84313ed3d1")

	msg := MLEMessage{
		Command:      0x00,
		FrameCounter: 7,
		KeySequence:  0,
		TLVs: []TLV{
			{Type: 0x00, Value: []byte{0x01, 0x23}},
			{Type: 0x0b, Value: unhex(t, "12345678aabbccdd")},
		},
	}
	var out [128]byte
	n, err := EncodeMLEMessage(aes.Software{}, &msg, mleKey, src, dst, out[:])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out[:n], want) {
		t.Fatalf("encode:\n got  %x\n want %x", out[:n], want)
	}

	got, err := DecodeMLEMessage(aes.Software{}, want, mleKey, src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if got.Command != 0 || got.FrameCounter != 7 || len(got.TLVs) != 2 || !bytes.Equal(got.TLVs[1].Value, msg.TLVs[1].Value) {
		t.Fatalf("decode: %+v", got)
	}

	// The AAD covers the full addresses: a different prefix must fail.
	other := src
	other[0] = 0xfd
	if _, err := DecodeMLEMessage(aes.Software{}, want, mleKey, other, dst); err != ErrAuthFailed {
		t.Fatalf("decode with another prefix: %v, want ErrAuthFailed", err)
	}
}
