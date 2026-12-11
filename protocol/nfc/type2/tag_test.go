package type2

import (
	"bytes"
	"testing"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

func TestTagReadWriteAndReadOnlyNAK(t *testing.T) {
	var buf [128]byte
	n, err := ndef.EncodeMessage([]ndef.Record{ndef.NewURIRecord("https://si-go.dev")}, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	uid := [7]byte{0x5F, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}

	var tag Tag
	if err := tag.Init(uid, buf[:n], true); err != nil {
		t.Fatalf("Tag.Init: %v", err)
	}

	var tx [64]byte
	// READ block 0 -> returns 16 bytes (Blocks 0..3, including CC at [12..15]).
	bits, crc := tag.HandleCommand([]byte{0x30, 0x00}, tx[:])
	if bits != 128 || !crc || tx[0] != 0x5F || tx[12] != 0xE1 || tx[13] != 0x10 {
		t.Fatalf("Type2 READ block 0 unexpected: bits=%d crc=%v tx=%x", bits, crc, tx[:16])
	}

	// WRITE block 2 (UID/Lock area) -> rejected with 4-bit NAK (0x00).
	bits, crc = tag.HandleCommand([]byte{0xA2, 0x02, 1, 2, 3, 4}, tx[:])
	if bits != 4 || crc || tx[0] != 0x00 {
		t.Fatalf("expected 4-bit NAK on protected block 2, got bits=%d tx=0x%x", bits, tx[0])
	}

	// WRITE block 10 -> 4-bit ACK (0x0A) and READ back verifies persistence.
	bits, crc = tag.HandleCommand([]byte{0xA2, 10, 0xCA, 0xFE, 0xBA, 0xBE}, tx[:])
	if bits != 4 || crc || tx[0] != 0x0A {
		t.Fatalf("expected 4-bit ACK on block 10, got bits=%d tx=0x%x", bits, tx[0])
	}
	bits, _ = tag.HandleCommand([]byte{0x30, 10}, tx[:])
	if bits != 128 || !bytes.Equal(tx[:4], []byte{0xCA, 0xFE, 0xBA, 0xBE}) {
		t.Fatalf("Type2 readback mismatch: %x", tx[:4])
	}

	extracted, err := tag.ExtractNDEFMessage()
	if err != nil || !bytes.Equal(extracted, buf[:n]) {
		t.Fatalf("ExtractNDEFMessage mismatch: %x vs %x (err=%v)", extracted, buf[:n], err)
	}
}
