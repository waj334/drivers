package thread

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

// TestGoldenThread pins key derivation, MLE and 6LoWPAN output bytes.
func TestGoldenThread(t *testing.T) {
	g := newGoldenSet(t)
	cfg := DefaultNetworkConfig()
	mleKey, macKey := DeriveThreadKeys(cfg.MasterKey, 3)
	g.add("mle-key", mleKey[:])
	g.add("mac-key", macKey[:])

	ext := [8]byte{0xF6, 0xCE, 0x36, 0, 0, 0, 0, 0x01}
	msg := MLEMessage{
		Command:      MLECmdAdvertisement,
		KeySequence:  3,
		FrameCounter: 0x01020304,
		TLVs: []TLV{
			{Type: TLVSourceAddress, Value: []byte{0x04, 0x00}},
			{Type: TLVVersion, Value: []byte{0x00, 0x04}},
		},
	}
	var wire [128]byte
	n, err := goldenEncodeMLE(&msg, mleKey, LinkLocalAddr(ext), LinkLocalAllNodes, wire[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("mle-advertisement", wire[:n])

	linkA, _ := newPipePair()
	cfg.RLOC16 = linkA.ShortAddr()
	node := goldenNewNode(linkA, cfg)
	if err := node.SendMLEAdvertisement(); err != nil {
		t.Fatal(err)
	}
	if err := node.SendUDP(UDPDatagram{
		SrcIP:    node.MeshLocalRLOCIPv6(),
		DstIP:    MeshLocalRLOCAddr(cfg.MeshLocalPrefix, MakeRLOC16(2, 0)),
		HopLimit: 64,
		SrcPort:  ThreadManagementPort,
		DstPort:  ThreadManagementPort,
		Payload:  bytes.Repeat([]byte("Thread-1.3-6LoWPAN-Fragment!"), 10),
	}, MakeRLOC16(2, 0), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; len(linkA.txToRx) > 0; i++ {
		f := <-linkA.txToRx
		var buf [ieee802154.MaxMACFrameLen]byte
		n, err := ieee802154.EncodeFrame(&f, buf[:])
		if err != nil {
			t.Fatal(err)
		}
		g.add("node-frame-"+string(rune('a'+i)), buf[:n])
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
