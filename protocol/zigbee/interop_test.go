package zigbee

import (
	"encoding/hex"
	"testing"
)

// TestNonceMatchesWireshark pins the CCM* nonce to Wireshark's
// zbee_sec_make_nonce (packet-zbee-security.c): the extended source address
// as a little-endian 64-bit value, the frame counter little-endian, then the
// security control byte with the level patched to 5 (ENC-MIC-32).
func TestNonceMatchesWireshark(t *testing.T) {
	src := [8]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77} // EUI-64 0x0011223344556677
	onAir := byte(0x28)                                            // key ID 1 (network), extended nonce, level 0
	eff := (onAir &^ 0x07) | 0x05
	n := buildZigbeeNonce(src, 0x01020304, eff)
	if got, want := hex.EncodeToString(n[:]), "7766554433221100"+"04030201"+"2d"; got != want {
		t.Fatalf("nonce %s, want %s", got, want)
	}
}
