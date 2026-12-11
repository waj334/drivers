package ieee802154

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoldenFrames pins the encoded bytes of plain and secured frames so that
// refactoring cannot change what goes on air.
func TestGoldenFrames(t *testing.T) {
	g := newGoldenSet(t)
	var key [16]byte
	for i := range key {
		key[i] = byte(0xA0 + i)
	}
	srcExt := [8]byte{0xAC, 0xDE, 0x48, 0x00, 0x00, 0x00, 0x00, 0x01}
	base := Frame{
		Type:       FrameData,
		AckRequest: true,
		Version:    1,
		Seq:        9,
		DstMode:    AddrShort,
		DstPANID:   0xBEEF,
		DstShort:   0x0001,
		SrcMode:    AddrExtended,
		SrcPANID:   0xBEEF,
		SrcExt:     srcExt,
		Payload:    []byte("Thread/Zigbee secured payload"),
	}

	var buf [MaxMACFrameLen]byte
	n, err := EncodeFrame(&base, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("plain", buf[:n])

	n, err = EncodeImmAck(0x5A, true, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("immack", buf[:n])

	for lvl := SecMIC32; lvl <= SecEncMIC128; lvl++ {
		f := base
		f.AuxSec = AuxSecurityHeader{Level: lvl, KeyIDMode: KeyIDIndex, FrameCounter: 0x0102, KeyIndex: 1}
		n, err := goldenEncodeSecured(&f, key, srcExt, buf[:])
		if err != nil {
			t.Fatalf("level %d: %v", lvl, err)
		}
		g.add("secured-level"+string(rune('0'+lvl)), buf[:n])
	}

	cmd := base
	cmd.Type = FrameMACCommand
	cmd.Payload = []byte{0x04, 0x11, 0x22, 0x33}
	cmd.AuxSec = AuxSecurityHeader{Level: SecEncMIC32, KeyIDMode: KeyIDSource4, FrameCounter: 7, KeySource: [8]byte{0, 0, 0, 1}, KeyIndex: 2}
	n, err = goldenEncodeSecured(&cmd, key, srcExt, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("secured-command", buf[:n])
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
