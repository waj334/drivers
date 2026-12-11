package zigbee

import (
	"encoding/binary"
	"testing"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// referenceAESMMO is the original allocating implementation of the
// Zigbee PRO B.1.3 padding, kept to check the streaming one.
func referenceAESMMO(msg []byte) [16]byte {
	var hash [16]byte
	bitLen := uint16(len(msg) * 8)
	rem := (len(msg) + 1) % 16
	zeros := (14 - rem + 16) % 16
	padded := make([]byte, len(msg)+1+zeros+2)
	copy(padded, msg)
	padded[len(msg)] = 0x80
	binary.BigEndian.PutUint16(padded[len(padded)-2:], bitLen)
	var blk [16]byte
	for off := 0; off < len(padded); off += 16 {
		copy(blk[:], padded[off:off+16])
		enc, _ := aes.Software{}.EncryptBlock(hash, blk)
		for j := 0; j < 16; j++ {
			hash[j] = enc[j] ^ blk[j]
		}
	}
	return hash
}

func TestAESMMOPaddingAllLengths(t *testing.T) {
	msg := make([]byte, 80)
	for i := range msg {
		msg[i] = byte(i*7 + 3)
	}
	for n := 0; n <= len(msg); n++ {
		got, err := AESMMO(aes.Software{}, msg[:n])
		if err != nil {
			t.Fatal(err)
		}
		if want := referenceAESMMO(msg[:n]); got != want {
			t.Fatalf("len %d: got %x want %x", n, got, want)
		}
	}
	if allocs := testing.AllocsPerRun(10, func() { _, _ = AESMMO(aes.Software{}, msg[:31]) }); allocs != 0 {
		t.Fatalf("AESMMO allocates %v times", allocs)
	}
}
