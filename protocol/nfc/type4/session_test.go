package type4

import (
	"bytes"
	"testing"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

var (
	selectApp  = []byte{0x02, 0x00, 0xA4, 0x04, 0x00, 0x07, 0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01, 0x00}
	selectNDEF = []byte{0x03, 0x00, 0xA4, 0x00, 0x0C, 0x02, 0xE1, 0x04}
	readBinary = []byte{0x02, 0x00, 0xB0, 0x00, 0x00, 0x02}
)

func sw(tx []byte, bits int) uint16 {
	n := bits / 8
	return uint16(tx[n-2])<<8 | uint16(tx[n-1])
}

// TestFieldLossThenReselect: after the field drops (the front end calls
// ResetSession), a fresh session must SELECT the application again before
// any file access succeeds.
func TestFieldLossThenReselect(t *testing.T) {
	var tag Tag
	if err := tag.Init([]byte{0xD0, 0, 0}, false); err != nil {
		t.Fatal(err)
	}
	var tx [64]byte
	for _, rx := range [][]byte{{0xE0, 0x80}, selectApp, selectNDEF} {
		tag.HandleCommand(rx, tx[:])
	}
	if bits, _ := tag.HandleCommand(readBinary, tx[:]); sw(tx[:], bits) != 0x9000 {
		t.Fatalf("READ BINARY in session: %04x", sw(tx[:], bits))
	}

	tag.ResetSession() // field lost

	if bits, _ := tag.HandleCommand(readBinary, tx[:]); sw(tx[:], bits) != 0x6986 {
		t.Fatalf("READ BINARY after field loss: %04x, want 6986", sw(tx[:], bits))
	}
	if bits, _ := tag.HandleCommand(selectNDEF, tx[:]); sw(tx[:], bits) != 0x6A86 {
		t.Fatalf("SELECT file without app: %04x, want 6A86", sw(tx[:], bits))
	}
	tag.HandleCommand([]byte{0xE0, 0x80}, tx[:])
	for _, rx := range [][]byte{selectApp, selectNDEF} {
		if bits, _ := tag.HandleCommand(rx, tx[:]); sw(tx[:], bits) != 0x9000 {
			t.Fatalf("re-select %x: %04x", rx, sw(tx[:], bits))
		}
	}
	if bits, _ := tag.HandleCommand(readBinary, tx[:]); sw(tx[:], bits) != 0x9000 || tx[2] != 3 {
		t.Fatalf("READ BINARY after re-select: %x", tx[:bits/8])
	}
}

// TestHandleAPDUDirect drives the APDU level without ISO-DEP framing, as a
// front end that terminates ISO-DEP itself does.
func TestHandleAPDUDirect(t *testing.T) {
	var msg [64]byte
	n, _ := ndef.EncodeMessage([]ndef.Record{ndef.NewURIRecord("https://si-go.dev")}, msg[:])
	var tag Tag
	if err := tag.Init(msg[:n], true); err != nil {
		t.Fatal(err)
	}
	var resp [80]byte
	if r := tag.HandleAPDU(selectApp[1:], resp[:]); r != 2 || resp[0] != 0x90 {
		t.Fatalf("SELECT app: %x", resp[:r])
	}
	if r := tag.HandleAPDU(selectNDEF[1:], resp[:]); r != 2 || resp[0] != 0x90 {
		t.Fatalf("SELECT NDEF: %x", resp[:r])
	}
	upd := []byte{0x00, 0xD6, 0x00, 0x00, 0x05, 0x00, 0x03, 0xD0, 0x00, 0x00}
	if r := tag.HandleAPDU(upd, resp[:]); r != 2 || resp[0] != 0x90 {
		t.Fatalf("UPDATE BINARY: %x", resp[:r])
	}
	var got [8]byte
	if k, err := tag.NDEFMessage(got[:]); err != nil || !bytes.Equal(got[:k], []byte{0xD0, 0, 0}) {
		t.Fatalf("NDEFMessage after phone write = %x, %v", got[:k], err)
	}
	if r := tag.HandleAPDU([]byte{0x00, 0xB0}, resp[:]); r != 2 || resp[0] != 0x67 {
		t.Fatalf("short APDU: %x", resp[:r])
	}
	if r := tag.HandleAPDU(selectApp[1:], resp[:1]); r != 0 {
		t.Fatalf("short resp buffer: %d", r)
	}
	if err := tag.SetNDEFMessage(make([]byte, MaxNDEFSize+1)); err != ndef.ErrBufferTooSmall {
		t.Fatalf("oversize update: %v", err)
	}
	if !bytes.Equal(tag.Message(), []byte{0xD0, 0, 0}) {
		t.Fatal("oversize update changed the message")
	}
}

func TestHandleCommandDoesNotAllocate(t *testing.T) {
	var tag Tag
	if err := tag.Init([]byte{0xD0, 0, 0}, false); err != nil {
		t.Fatal(err)
	}
	var tx [64]byte
	if n := testing.AllocsPerRun(100, func() {
		tag.HandleCommand(selectApp, tx[:])
		tag.HandleCommand(selectNDEF, tx[:])
		tag.HandleCommand(readBinary, tx[:])
	}); n != 0 {
		t.Fatalf("HandleCommand allocates %v times", n)
	}
}
