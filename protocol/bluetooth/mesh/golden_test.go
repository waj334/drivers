package mesh

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoldenMesh pins key derivation, network PDU, beacon and node output bytes.
func TestGoldenMesh(t *testing.T) {
	g := newGoldenSet(t)
	netKey := [16]byte{0x7d, 0xd7, 0x36, 0x4c, 0xd8, 0x42, 0xad, 0x18, 0xc1, 0x7c, 0x2b, 0x82, 0x0c, 0x84, 0xc3, 0xd6}
	appKey := [16]byte{0x63, 0x96, 0x47, 0x71, 0x73, 0x4f, 0xbd, 0x76, 0xe3, 0xb4, 0x05, 0x19, 0xd1, 0xd9, 0x4a, 0x48}
	devKey := [16]byte{0x9d, 0x6d, 0xd0, 0xe9, 0x6e, 0xb2, 0x5d, 0xc1, 0x9a, 0x40, 0xed, 0x99, 0x14, 0xf8, 0xf0, 0x3f}

	keys, err := goldenDeriveNetworkKeys(netKey)
	if err != nil {
		t.Fatal(err)
	}
	g.add("nid", []byte{keys.NID})
	g.add("encryption-key", keys.EncryptionKey[:])
	g.add("privacy-key", keys.PrivacyKey[:])
	g.add("network-id", keys.NetworkID[:])
	g.add("beacon-key", keys.BeaconKey[:])

	pdu := NetworkPDU{IVI: 0, NID: keys.NID, CTL: false, TTL: 4, Seq: 0x3129AB, Src: 0x0003, Dst: 0x1201, TransportLen: 7}
	copy(pdu.TransportPDU[:], []byte{0x66, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15})
	var wire [MaxNetworkPDULen]byte
	out, err := goldenEncryptNetworkPDU(&keys, 0x12345678, &pdu, wire[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("network-pdu", out)

	var bbuf [32]byte
	beacon, err := goldenBuildBeacon(&keys, false, true, 0x12345678, bbuf[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("secure-beacon", beacon)

	bearer := &memBearer{}
	node := goldenNewNode(bearer)
	if err := node.Provision(netKey, devKey, 0x12345678, 0x0003); err != nil {
		t.Fatal(err)
	}
	if err := node.AddAppKey(0, appKey); err != nil {
		t.Fatal(err)
	}
	if err := node.SendGenericOnOff(0, 0xC000, true, 5, false); err != nil {
		t.Fatal(err)
	}
	long := []byte("segmented access payload exceeding one PDU")
	if err := node.PublishAccess(0, 0x1201, 0xC10203, long); err != nil {
		t.Fatal(err)
	}
	for i, f := range bearer.frames {
		g.add("node-ad-"+string(rune('a'+i)), append([]byte{f.adType}, f.payload...))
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
