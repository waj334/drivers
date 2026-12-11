package type4_test

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
	"pkg.si-go.dev/drivers/protocol/nfc/type2"
	"pkg.si-go.dev/drivers/protocol/nfc/type4"
)

// TestGoldenNFC pins, across ndef, type2 and type4, NDEF encoding and the on-air replies of both tag types.
func TestGoldenNFC(t *testing.T) {
	g := newGoldenSet(t)
	var buf [256]byte
	n, err := ndef.EncodeMessage([]ndef.Record{
		ndef.NewURIRecord("https://si-go.dev/xiao"),
		ndef.NewTextRecord("en", "SiGo golden"),
		ndef.NewMediaRecord("application/x-sigo", []byte{1, 2, 3}),
		ndef.NewExternalRecord("si-go.dev:golden", []byte("ext")),
	}, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	msg := buf[:n]
	g.add("ndef-message", msg)

	reply := func(name string, h func(rx, tx []byte) (int, bool), rx []byte) {
		var tx [256]byte
		bits, crc := h(rx, tx[:])
		out := []byte{byte(bits >> 8), byte(bits), 0}
		if crc {
			out[2] = 1
		}
		g.add(name, append(out, tx[:(bits+7)/8]...))
	}

	var t2 type2.Tag
	if err := t2.Init([7]byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}, msg, true); err != nil {
		t.Fatal(err)
	}
	for _, page := range []byte{0, 3, 4, 8, 12, 0xFF} {
		reply("t2-read-"+hex.EncodeToString([]byte{page}), t2.HandleCommand, []byte{0x30, page})
	}
	reply("t2-write", t2.HandleCommand, []byte{0xA2, 0x05, 1, 2, 3, 4})
	reply("t2-write-lock", t2.HandleCommand, []byte{0xA2, 0x02, 1, 2, 3, 4})
	reply("t2-halt", t2.HandleCommand, []byte{0x50, 0x00})

	var t4 type4.Tag
	if err := t4.Init(msg, false); err != nil {
		t.Fatal(err)
	}
	for i, rx := range [][]byte{
		{0xE0, 0x80},
		{0x02, 0x00, 0xA4, 0x04, 0x00, 0x07, 0xD2, 0x76, 0x00, 0x00, 0x85, 0x01, 0x01, 0x00},
		{0x03, 0x00, 0xA4, 0x00, 0x0C, 0x02, 0xE1, 0x03},
		{0x02, 0x00, 0xB0, 0x00, 0x00, 0x0F},
		{0x03, 0x00, 0xA4, 0x00, 0x0C, 0x02, 0xE1, 0x04},
		{0x02, 0x00, 0xB0, 0x00, 0x00, 0x40},
		{0x03, 0x00, 0xD6, 0x00, 0x00, 0x02, 0x00, 0x00},
		{0xB2},
		{0xC2},
		{0x02, 0x00, 0xB0, 0x00, 0x00, 0x02},
	} {
		reply("t4-step-"+string(rune('a'+i)), t4.HandleCommand, rx)
	}
	g.check()
}

// goldenSet compares named byte outputs against testdata/golden.txt. Set
// SIGO_GOLDEN_RECORD=1 to rewrite the file from the current outputs.
type goldenSet struct {
	t     *testing.T
	names []string
	got   map[string]string
}

func newGoldenSet(t *testing.T) *goldenSet {
	return &goldenSet{t: t, got: map[string]string{}}
}

func (g *goldenSet) add(name string, b []byte) {
	g.t.Helper()
	if _, dup := g.got[name]; dup {
		g.t.Fatalf("duplicate golden name %q", name)
	}
	g.names = append(g.names, name)
	g.got[name] = hex.EncodeToString(b)
}

func (g *goldenSet) check() {
	g.t.Helper()
	path := filepath.Join("testdata", "golden.txt")
	if os.Getenv("SIGO_GOLDEN_RECORD") == "1" {
		var sb strings.Builder
		for _, n := range g.names {
			sb.WriteString(n + " " + g.got[n] + "\n")
		}
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			g.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
			g.t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		g.t.Fatal(err)
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		name, value, _ := strings.Cut(line, " ")
		want[name] = value
	}
	if len(want) != len(g.got) {
		g.t.Errorf("golden has %d entries, test produced %d", len(want), len(g.got))
	}
	for _, n := range g.names {
		if want[n] != g.got[n] {
			g.t.Errorf("%s:\n got  %s\n want %s", n, g.got[n], want[n])
		}
	}
}
