package type2

import (
	"bytes"
	"testing"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
)

// readMessage reads the NDEF TLV area page by page through the command
// handler, as a phone does, and extracts the message.
func readMessage(t *testing.T, tag *Tag) []byte {
	t.Helper()
	var image []byte
	var tx [32]byte
	for page := byte(4); page < 4+64; page += 4 {
		bits, _ := tag.HandleCommand([]byte{0x30, page}, tx[:])
		if bits != 16*8 {
			t.Fatalf("READ page %d: %d bits", page, bits)
		}
		image = append(image, tx[:16]...)
	}
	if image[0] != 0x03 {
		t.Fatalf("no NDEF TLV at page 4: %x", image[:4])
	}
	return image[2 : 2+int(image[1])]
}

// TestSetNDEFMessageIsAllOrNothing checks that an update either replaces the
// whole message or, when it does not fit, leaves the previous one readable.
func TestSetNDEFMessageIsAllOrNothing(t *testing.T) {
	var a, b [128]byte
	na, _ := ndef.EncodeMessage([]ndef.Record{ndef.NewTextRecord("en", "first message")}, a[:])
	nb, _ := ndef.EncodeMessage([]ndef.Record{ndef.NewURIRecord("https://si-go.dev/second")}, b[:])

	var tag Tag
	if err := tag.Init([7]byte{4, 1, 2, 3, 4, 5, 6}, a[:na], true); err != nil {
		t.Fatal(err)
	}
	if got := readMessage(t, &tag); !bytes.Equal(got, a[:na]) {
		t.Fatalf("initial read %x", got)
	}
	if err := tag.SetNDEFMessage(b[:nb]); err != nil {
		t.Fatal(err)
	}
	if got := readMessage(t, &tag); !bytes.Equal(got, b[:nb]) {
		t.Fatalf("updated read %x", got)
	}
	if err := tag.SetNDEFMessage(make([]byte, MemorySize)); err != ndef.ErrBufferTooSmall {
		t.Fatalf("oversize update: %v", err)
	}
	if got := readMessage(t, &tag); !bytes.Equal(got, b[:nb]) {
		t.Fatalf("oversize update changed the message: %x", got)
	}
	if err := tag.Init([7]byte{}, make([]byte, MemorySize), true); err != ndef.ErrBufferTooSmall {
		t.Fatalf("oversize Init: %v", err)
	}
	if got := readMessage(t, &tag); !bytes.Equal(got, b[:nb]) {
		t.Fatalf("oversize Init changed the tag: %x", got)
	}

	var dst [128]byte
	n, err := tag.NDEFMessage(dst[:])
	if err != nil || !bytes.Equal(dst[:n], b[:nb]) {
		t.Fatalf("NDEFMessage = %x, %v", dst[:n], err)
	}
	if _, err := tag.NDEFMessage(dst[:nb-1]); err != ndef.ErrBufferTooSmall {
		t.Fatalf("short NDEFMessage dst: %v", err)
	}
}

// TestImageStandalone builds a small (NTAG213-sized) image without a Tag, as
// a tag-chip driver would, and checks the CC and the three-byte TLV form.
func TestImageStandalone(t *testing.T) {
	img := make(Image, 180)
	if err := img.Format([7]byte{4, 1, 2, 3, 4, 5, 6}, false); err != nil {
		t.Fatal(err)
	}
	if img[12] != 0xE1 || img[14] != byte((180-16)/8) || img[15] != 0x0F {
		t.Fatalf("CC = %x", img[12:16])
	}
	if !img.FitsNDEF(180-16-3) || img.FitsNDEF(180-16-2) {
		t.Fatal("FitsNDEF bounds")
	}
	msg := bytes.Repeat([]byte{0xAB}, 161)
	if err := img.SetNDEFMessage(msg); err != nil {
		t.Fatal(err)
	}
	got, err := img.ExtractNDEFMessage()
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("extract: %v", err)
	}

	big := make(Image, MemorySize)
	if err := big.Format([7]byte{}, true); err != nil {
		t.Fatal(err)
	}
	long := bytes.Repeat([]byte{0x5A}, 300)
	if err := big.SetNDEFMessage(long); err != nil {
		t.Fatal(err)
	}
	if big[16] != 0x03 || big[17] != 0xFF || big[18] != 0x01 || big[19] != 0x2C || big[20+300] != 0xFE {
		t.Fatalf("three-byte TLV header: %x", big[16:20])
	}
	if got, _ := big.ExtractNDEFMessage(); !bytes.Equal(got, long) {
		t.Fatal("long extract mismatch")
	}

	if err := make(Image, 20).Format([7]byte{}, true); err != ndef.ErrBufferTooSmall {
		t.Fatalf("tiny image: %v", err)
	}
	bad := make(Image, 64)
	_ = bad.Format([7]byte{}, true)
	bad[16], bad[17] = 0x03, 0x40 // length runs past the image
	if _, err := bad.ExtractNDEFMessage(); err != ndef.ErrMalformedNDEF {
		t.Fatalf("malformed TLV: %v", err)
	}
}

func TestHandleCommandDoesNotAllocate(t *testing.T) {
	var tag Tag
	if err := tag.Init([7]byte{4, 1, 2, 3, 4, 5, 6}, []byte{0xD0, 0, 0}, true); err != nil {
		t.Fatal(err)
	}
	var tx [32]byte
	read := []byte{0x30, 4}
	write := []byte{0xA2, 8, 1, 2, 3, 4}
	if n := testing.AllocsPerRun(100, func() {
		tag.HandleCommand(read, tx[:])
		tag.HandleCommand(write, tx[:])
	}); n != 0 {
		t.Fatalf("HandleCommand allocates %v times", n)
	}
}
