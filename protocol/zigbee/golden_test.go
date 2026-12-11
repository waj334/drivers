package zigbee

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

// TestGoldenZigbee pins hash, beacon, NWK, APS, ZCL and node output bytes.
func TestGoldenZigbee(t *testing.T) {
	g := newGoldenSet(t)
	cfg := DefaultNetworkConfig()

	h, err := goldenAESMMO([]byte("SiGo Zigbee golden AES-MMO input of 37 b"))
	if err != nil {
		t.Fatal(err)
	}
	g.add("aes-mmo", h[:])
	kh, err := goldenKeyHash(cfg.LinkKey, 0x00)
	if err != nil {
		t.Fatal(err)
	}
	g.add("key-hash", kh[:])

	var buf [ieee802154.MaxMACFrameLen]byte
	n, err := EncodeBeacon(&Beacon{
		ProtocolID: 0, StackProfile: StackProfileZigbeePRO, ProtocolVersion: ProtocolVersionZigbeePRO,
		RouterCapacity: true, DeviceDepth: 1, EndDeviceCapacity: true,
		ExtendedPANID: cfg.ExtendedPANID, TxOffset: 0xFFFFFF, UpdateID: 2,
	}, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("beacon", buf[:n])

	n, err = EncodeZCLFrame(&ZCLFrame{ClusterSpecific: true, SeqNum: 7, CommandID: ZCLCmdOnOffToggle}, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	zcl := append([]byte(nil), buf[:n]...)
	g.add("zcl", zcl)

	n, err = EncodeAPSFrame(&APSFrame{
		DeliveryMode: APSDeliveryUnicast, DstEndpoint: 1, ClusterID: ClusterOnOff,
		ProfileID: ProfileHomeAutomation, SrcEndpoint: 1, Counter: 3, Payload: zcl,
	}, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	aps := append([]byte(nil), buf[:n]...)
	g.add("aps", aps)

	n, err = goldenEncodeNWK(&NWKFrame{
		FrameType: NWKFrameData, DiscoverRoute: 1, Security: true,
		DstShort: 0x0000, SrcShort: 0x1001, Radius: DefaultRadius, SeqNum: 9,
		HasSrcIEEE: true, SrcIEEE: [8]byte{0x00, 0x12, 0x4B, 0x00, 0x01, 0x02, 0x03, 0x04},
		FrameCounter: 0x00000042, AuxSrcIEEE: [8]byte{0x00, 0x12, 0x4B, 0x00, 0x01, 0x02, 0x03, 0x04},
		KeySeqNum: 0, Payload: aps,
	}, cfg.NetworkKey, buf[:])
	if err != nil {
		t.Fatal(err)
	}
	g.add("nwk-secured", buf[:n])

	linkA, _ := newZBPipePair()
	node := goldenNewNode(linkA, cfg)
	if err := node.SendOnOff(CoordinatorShortAddr, 1, ZCLCmdOnOffOn); err != nil {
		t.Fatal(err)
	}
	if err := node.ReportTemperatureCentiC(BroadcastRxOnWhenIdle, 1, 2150); err != nil {
		t.Fatal(err)
	}
	for i := 0; len(linkA.tx) > 0; i++ {
		f := <-linkA.tx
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
