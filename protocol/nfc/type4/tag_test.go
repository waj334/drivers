package type4

import (
	"bytes"
	"encoding/binary"
	"testing"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

func TestTagISODEPAPDUFlow(t *testing.T) {
	var buf [128]byte
	n, _ := ndef.EncodeMessage([]ndef.Record{ndef.NewTextRecord("en", "Type4A")}, buf[:])

	var tag Tag
	if err := tag.Init(buf[:n], true); err != nil {
		t.Fatal(err)
	}

	var tx [128]byte
	// 1. RATS (E0 80) -> 5-byte ATS (05 78 80 70 02)
	bits, crc := tag.HandleCommand([]byte{0xE0, 0x80}, tx[:])
	if bits != 40 || !crc || tx[0] != 0x05 || tx[1] != 0x78 {
		t.Fatalf("RATS failed: bits=%d tx=%x", bits, tx[:5])
	}

	// 2. SELECT NDEF Tag Application AID (D2760000850101)
	selAID := []byte{0x02, 0x00, 0xA4, 0x04, 0x00, 0x07, 0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01, 0x00}
	bits, _ = tag.HandleCommand(selAID, tx[:])
	if bits != 24 || tx[1] != 0x90 || tx[2] != 0x00 {
		t.Fatalf("SELECT AID failed: bits=%d tx=%x", bits, tx[:bits/8])
	}

	// 3. SELECT NDEF File E104 & READ BINARY
	selNDEF := []byte{0x03, 0x00, 0xA4, 0x00, 0x0C, 0x02, 0xE1, 0x04}
	bits, _ = tag.HandleCommand(selNDEF, tx[:])
	if bits != 24 || tx[1] != 0x90 {
		t.Fatalf("SELECT E104 failed: %x", tx[:bits/8])
	}

	readNDEF := []byte{0x02, 0x00, 0xB0, 0x00, 0x00, byte(2 + n)}
	bits, _ = tag.HandleCommand(readNDEF, tx[:])
	gotLen := int(binary.BigEndian.Uint16(tx[1:3]))
	if gotLen != n || !bytes.Equal(tx[3:3+n], buf[:n]) {
		t.Fatalf("READ BINARY E104 mismatch: len=%d payload=%x", gotLen, tx[1:bits/8])
	}
}
