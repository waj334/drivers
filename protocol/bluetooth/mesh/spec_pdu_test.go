package mesh

import (
	"bytes"
	"testing"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// TestMeshSpecNetworkPDUMessage1 checks network-layer encryption and
// obfuscation against Mesh Profile v1.0.1 §8.3.1 (sample message #1: a
// control message from 0x1201 to 0xfffd).
func TestMeshSpecNetworkPDUMessage1(t *testing.T) {
	var netKey [16]byte
	copy(netKey[:], mustHex(t, "7dd7364cd842ad18c17c2b820c84c3d6"))
	keys, err := DeriveNetworkKeys(aes.Software{}, netKey)
	if err != nil {
		t.Fatal(err)
	}
	if keys.NID != 0x68 {
		t.Fatalf("NID = %#x, want 0x68", keys.NID)
	}
	pdu := NetworkPDU{CTL: true, TTL: 0, Seq: 1, Src: 0x1201, Dst: 0xfffd}
	pdu.TransportLen = uint8(copy(pdu.TransportPDU[:], mustHex(t, "034b50057e400000010000")))

	var wire [MaxNetworkPDULen]byte
	got, err := EncryptNetworkPDU(aes.Software{}, &keys, 0x12345678, &pdu, wire[:])
	if err != nil {
		t.Fatal(err)
	}
	want := mustHex(t, "68eca487516765b5e5bfdacbaf6cb7fb6bff871f035444ce83a670df")
	if !bytes.Equal(got, want) {
		t.Fatalf("network PDU:\n got  %x\n want %x", got, want)
	}

	var out NetworkPDU
	if _, err := DecryptNetworkPDU(aes.Software{}, &keys, 0x12345678, want, &out); err != nil {
		t.Fatal(err)
	}
	if !out.CTL || out.Seq != 1 || out.Src != 0x1201 || out.Dst != 0xfffd ||
		!bytes.Equal(out.TransportPDU[:out.TransportLen], pdu.TransportPDU[:pdu.TransportLen]) {
		t.Fatalf("decrypt: %+v", out)
	}
}
