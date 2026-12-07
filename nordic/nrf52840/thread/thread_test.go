package thread

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/drivers/nordic/nrf52840/ieee802154"
)

type pipe802154 struct {
	ch     uint8
	panID  uint16
	short  uint16
	ext    [8]byte
	seq    uint8
	txToRx chan ieee802154.Frame
	rxFrom chan ieee802154.Frame
}

func newPipePair() (*pipe802154, *pipe802154) {
	ab := make(chan ieee802154.Frame, 32)
	ba := make(chan ieee802154.Frame, 32)
	a := &pipe802154{
		ch:     15,
		panID:  0x1234,
		short:  MakeRLOC16(1, 0),
		ext:    [8]byte{0xF6, 0xCE, 0x36, 0, 0, 0, 0, 0x01},
		txToRx: ab,
		rxFrom: ba,
	}
	b := &pipe802154{
		ch:     15,
		panID:  0x1234,
		short:  MakeRLOC16(2, 0),
		ext:    [8]byte{0xF6, 0xCE, 0x36, 0, 0, 0, 0, 0x02},
		txToRx: ba,
		rxFrom: ab,
	}
	return a, b
}

func (p *pipe802154) Channel() uint8                 { return p.ch }
func (p *pipe802154) SetChannel(ch uint8) error      { p.ch = ch; return nil }
func (p *pipe802154) PANID() uint16                  { return p.panID }
func (p *pipe802154) ShortAddr() uint16              { return p.short }
func (p *pipe802154) ExtendedAddr() [8]byte          { return p.ext }
func (p *pipe802154) NextSeq() uint8                 { s := p.seq; p.seq++; return s }
func (p *pipe802154) TransmitFrame(f *ieee802154.Frame) error {
	cp := *f
	cp.Payload = append([]byte(nil), f.Payload...)
	p.txToRx <- cp
	return nil
}
func (p *pipe802154) ReceiveFrame(timeout time.Duration) (ieee802154.Frame, error) {
	select {
	case f := <-p.rxFrom:
		return f, nil
	case <-time.After(timeout):
		return ieee802154.Frame{}, ieee802154.ErrTimeout
	}
}

func TestThread6LoWPANCompressionFragmentationAndMLE(t *testing.T) {
	linkA, linkB := newPipePair()
	cfgA := DefaultNetworkConfig()
	cfgA.RLOC16 = linkA.ShortAddr()
	cfgB := DefaultNetworkConfig()
	cfgB.RLOC16 = linkB.ShortAddr()

	nodeA := NewNode(linkA, cfgA)
	nodeB := NewNode(linkB, cfgB)

	// 1. MLE Advertisement (Link-Local fe80:: -> ff02::1 UDP port 19788, AES-CCM* MIC-32).
	if err := nodeA.SendMLEAdvertisement(); err != nil {
		t.Fatalf("SendMLEAdvertisement: %v", err)
	}
	dgram, err := nodeB.ReceiveUDP(100 * time.Millisecond)
	if err != nil {
		t.Fatalf("ReceiveUDP MLE: %v", err)
	}
	if dgram.DstPort != MLEUDPPort || dgram.HopLimit != 255 {
		t.Fatalf("unexpected MLE UDP header: %+v", dgram)
	}
	mleMsg, err := nodeB.DecodeMLE(dgram)
	if err != nil {
		t.Fatalf("DecodeMLE: %v", err)
	}
	if mleMsg.Command != MLECmdAdvertisement || len(mleMsg.TLVs) != 3 {
		t.Fatalf("unexpected MLE Advertisement: %+v", mleMsg)
	}

	// 2. Multi-fragment Mesh-Local RLOC16 CoAP Management UDP datagram (260 bytes > 127B 802.15.4 MTU).
	largePayload := bytes.Repeat([]byte("Thread-1.3-6LoWPAN-Fragment!"), 10) // 280 bytes
	err = nodeA.SendUDP(UDPDatagram{
		SrcIP:    nodeA.MeshLocalRLOCIPv6(),
		DstIP:    nodeB.MeshLocalRLOCIPv6(),
		HopLimit: 64,
		SrcPort:  ThreadManagementPort, // 0xF0BF -> 4-bit NHC-UDP port compression!
		DstPort:  ThreadManagementPort,
		Payload:  largePayload,
	}, linkB.ShortAddr(), nil)
	if err != nil {
		t.Fatalf("SendUDP fragmented: %v", err)
	}
	if len(linkA.txToRx) < 3 {
		t.Fatalf("expected >= 3 802.15.4 fragments in flight, got %d", len(linkA.txToRx))
	}

	gotUDP, err := nodeB.ReceiveUDP(100 * time.Millisecond)
	if err != nil {
		t.Fatalf("ReceiveUDP fragmented: %v", err)
	}
	if gotUDP.SrcIP != nodeA.MeshLocalRLOCIPv6() || gotUDP.DstIP != nodeB.MeshLocalRLOCIPv6() ||
		gotUDP.SrcPort != ThreadManagementPort || !bytes.Equal(gotUDP.Payload, largePayload) {
		t.Fatalf("reassembled UDP mismatch: src=%x dst=%x len=%d", gotUDP.SrcIP, gotUDP.DstIP, len(gotUDP.Payload))
	}
}
