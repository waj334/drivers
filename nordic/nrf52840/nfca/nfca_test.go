package nfca

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestNDEFMultiRecordCodec(t *testing.T) {
	in := []Record{
		NewURIRecord("https://si-go.dev/nrf52840"),
		NewTextRecord("en", "Seeed XIAO nRF52840 Sense"),
		NewMediaRecord("application/octet-stream", []byte{0xDE, 0xAD, 0xBE, 0xEF}),
	}

	var wire [256]byte
	n, err := EncodeMessage(in, wire[:])
	if err != nil {
		t.Fatalf("EncodeMessage: %v", err)
	}

	var out [4]Record
	cnt, err := DecodeRecords(wire[:n], out[:])
	if err != nil || cnt != 3 {
		t.Fatalf("DecodeRecords: cnt=%d err=%v", cnt, err)
	}

	uri, err := DecodeURI(out[0])
	if err != nil || uri != "https://si-go.dev/nrf52840" {
		t.Fatalf("DecodeURI = %q, err=%v", uri, err)
	}
	lang, txt, err := DecodeText(out[1])
	if err != nil || lang != "en" || txt != "Seeed XIAO nRF52840 Sense" {
		t.Fatalf("DecodeText = (%q, %q), err=%v", lang, txt, err)
	}
	if string(out[2].Type) != "application/octet-stream" || !bytes.Equal(out[2].Payload, []byte{0xDE, 0xAD, 0xBE, 0xEF}) {
		t.Fatalf("Media record mismatch: %+v", out[2])
	}
}

func TestType2TagReadWriteAndReadOnlyNAK(t *testing.T) {
	var ndef [128]byte
	n, err := EncodeMessage([]Record{NewURIRecord("https://si-go.dev")}, ndef[:])
	if err != nil {
		t.Fatal(err)
	}
	uid := [7]byte{0x5F, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}

	var tag Type2Tag
	if err := tag.Init(uid, ndef[:n], true); err != nil {
		t.Fatalf("Type2Tag.Init: %v", err)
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
	if err != nil || !bytes.Equal(extracted, ndef[:n]) {
		t.Fatalf("ExtractNDEFMessage mismatch: %x vs %x (err=%v)", extracted, ndef[:n], err)
	}
}

func TestType4ATagISODEPAPDUFlow(t *testing.T) {
	var ndef [128]byte
	n, _ := EncodeMessage([]Record{NewTextRecord("en", "Type4A")}, ndef[:])

	var tag Type4ATag
	if err := tag.Init(ndef[:n], true); err != nil {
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
	if gotLen != n || !bytes.Equal(tx[3:3+n], ndef[:n]) {
		t.Fatalf("READ BINARY E104 mismatch: len=%d payload=%x", gotLen, tx[1:bits/8])
	}
}
