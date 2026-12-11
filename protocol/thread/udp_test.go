package thread

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

var _ UDP = NodeUDP[*pipe802154, aes.Software]{}

func TestNodeUDPResolvesAndDelivers(t *testing.T) {
	linkA, linkB := newPipePair()
	cfgA, cfgB := DefaultNetworkConfig(), DefaultNetworkConfig()
	cfgA.RLOC16, cfgB.RLOC16 = linkA.ShortAddr(), linkB.ShortAddr()
	nodeA := NewNode(linkA, aes.Software{}, cfgA)
	nodeB := NewNode(linkB, aes.Software{}, cfgB)
	ua, ub := nodeA.UDP(), nodeB.UDP()

	cases := []struct {
		name    string
		dst     [16]byte
		macDst  uint16
		macExt  bool
		wantSrc [16]byte
	}{
		{"link-local EUI", nodeB.LinkLocalIPv6(), 0, true, nodeA.LinkLocalIPv6()},
		{"mesh-local RLOC", nodeB.MeshLocalRLOCIPv6(), linkB.ShortAddr(), false, nodeA.MeshLocalRLOCIPv6()},
		{"ff02::1", LinkLocalAllNodes, ieee802154.BroadcastShortAddr, false, nodeA.LinkLocalIPv6()},
		{"ff03::1", realmLocalAllNodes, ieee802154.BroadcastShortAddr, false, nodeA.MeshLocalRLOCIPv6()},
	}
	for _, c := range cases {
		payload := []byte("udp:" + c.name)
		if err := ua.SendUDP(c.dst, 5683, 5684, payload); err != nil {
			t.Fatalf("%s: send: %v", c.name, err)
		}
		f := <-linkA.txToRx
		if c.macExt {
			if f.DstMode != ieee802154.AddrExtended || f.DstExt != linkB.ext {
				t.Fatalf("%s: MAC dst %v %x", c.name, f.DstMode, f.DstExt)
			}
		} else if f.DstMode != ieee802154.AddrShort || f.DstShort != c.macDst {
			t.Fatalf("%s: MAC dst %v %#x", c.name, f.DstMode, f.DstShort)
		}
		linkA.txToRx <- f

		var buf [64]byte
		ind, n, err := ub.ReceiveUDP(buf[:], 100*time.Millisecond)
		if err != nil {
			t.Fatalf("%s: receive: %v", c.name, err)
		}
		if !bytes.Equal(buf[:n], payload) || ind.Dst != c.dst || ind.Src != c.wantSrc || ind.SrcPort != 5684 || ind.DstPort != 5683 {
			t.Fatalf("%s: got %+v %q", c.name, ind, buf[:n])
		}
	}

	var unroutable [16]byte
	copy(unroutable[:], []byte{0x20, 0x01, 0x0d, 0xb8})
	unroutable[15] = 1
	if err := ua.SendUDP(unroutable, 1, 1, nil); err != ErrNoRoute {
		t.Fatalf("global address: %v, want ErrNoRoute", err)
	}
	ml := nodeB.MeshLocalRLOCIPv6()
	ml[11] = 0x12 // mesh-local, not an RLOC IID
	if err := ua.SendUDP(ml, 1, 1, nil); err != ErrNoRoute {
		t.Fatalf("mesh-local EID: %v, want ErrNoRoute", err)
	}

	if err := ua.SendUDP(nodeB.MeshLocalRLOCIPv6(), 1, 1, make([]byte, 40)); err != nil {
		t.Fatal(err)
	}
	var small [8]byte
	if _, _, err := ub.ReceiveUDP(small[:], 100*time.Millisecond); err != ErrShortBuffer {
		t.Fatalf("short buffer: %v", err)
	}
}
