package zigbee

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
	"pkg.si-go.dev/drivers/digi/xbee"
	"pkg.si-go.dev/drivers/digi/xbee/xbeetest"
	"pkg.si-go.dev/drivers/protocol/ieee802154"
	pzigbee "pkg.si-go.dev/drivers/protocol/zigbee"
)

// status answers each 0x11 with a 0x8B carrying delivery and the 16-bit
// address the module "discovered".
func status(delivery byte, dst16 uint16) func(*xbeetest.Module, []byte) {
	return func(m *xbeetest.Module, f []byte) {
		if f[0] == xbee.FrameExplicitRequest {
			m.Emit([]byte{xbee.FrameTransmitStatus, f[1], byte(dst16 >> 8), byte(dst16), 0, delivery, 0})
		}
	}
}

func uartDevice(t *testing.T) (*xbeetest.Module, *Device[*xbee.UART[*xbeetest.Module]]) {
	m := xbeetest.New(true)
	m.ReadChunk = 5
	return m, New(xbee.NewAPI(xbee.NewUART(m, true)), 0xE8)
}

func spiDevice(t *testing.T) (*xbeetest.Module, *Device[*xbee.SPI[xbeetest.SPIBus, *xbeetest.Pin]]) {
	m := xbeetest.New(false)
	tr, err := xbee.NewSPI(xbeetest.SPIBus{M: m}, m.CS, m.ATTN)
	if err != nil {
		t.Fatal(err)
	}
	return m, New(xbee.NewAPI(tr), 0xE8)
}

// sentAPS is what one backend put on the air (or handed the module).
type sentAPS struct {
	dstEP, srcEP     uint8
	profile, cluster uint16
	payload          []byte
}

func fromExplicit(f []byte) sentAPS {
	return sentAPS{dstEP: f[13], srcEP: f[12], cluster: uint16(f[14])<<8 | uint16(f[15]),
		profile: uint16(f[16])<<8 | uint16(f[17]), payload: append([]byte(nil), f[20:]...)}
}

// pipe is a minimal ieee802154.Link that records transmitted frames.
type pipe struct {
	sent []ieee802154.Frame
	seq  uint8
}

func (p *pipe) PANID() uint16         { return 0x1A62 }
func (p *pipe) ShortAddr() uint16     { return 0x0001 }
func (p *pipe) ExtendedAddr() [8]byte { return [8]byte{1, 2, 3, 4, 5, 6, 7, 8} }
func (p *pipe) NextSeq() uint8        { p.seq++; return p.seq }
func (p *pipe) TransmitFrame(f *ieee802154.Frame) error {
	cp := *f
	cp.Payload = append([]byte(nil), f.Payload...)
	p.sent = append(p.sent, cp)
	return nil
}
func (p *pipe) ReceiveFrame(time.Duration) (ieee802154.Frame, error) {
	return ieee802154.Frame{}, ieee802154.ErrTimeout
}

// TestSameZCLOnEveryBackend sends one ZCL command through the host node's
// APSData adapter and through XBee over UART and SPI, and compares the
// application bytes and metadata each backend carries.
func TestSameZCLOnEveryBackend(t *testing.T) {
	send := func(aps pzigbee.APSData) {
		t.Helper()
		c := pzigbee.NewClient(aps)
		if err := c.SendZCL(pzigbee.UnicastShort(0x1234), 1, pzigbee.ProfileHomeAutomation, pzigbee.ClusterOnOff,
			pzigbee.ZCLFrame{ClusterSpecific: true, DisableDefaultResponse: true, CommandID: pzigbee.ZCLCmdOnOffToggle, SeqNum: 7}, 0); err != nil {
			t.Fatal(err)
		}
	}

	link := &pipe{}
	cfg := pzigbee.DefaultNetworkConfig()
	cfg.Endpoint = 0xE8
	node := pzigbee.NewNode(link, aes.Software{}, cfg)
	send(pzigbee.NewNodeAPS(node))
	nwk, err := pzigbee.DecodeNWKFrame(aes.Software{}, link.sent[0].Payload, cfg.NetworkKey)
	if err != nil {
		t.Fatal(err)
	}
	apsFrame, err := pzigbee.DecodeAPSFrame(nwk.Payload)
	if err != nil {
		t.Fatal(err)
	}
	want := sentAPS{apsFrame.DstEndpoint, apsFrame.SrcEndpoint, apsFrame.ProfileID, apsFrame.ClusterID, apsFrame.Payload}
	if nwk.DstShort != 0x1234 {
		t.Fatalf("node NWK dst %#x", nwk.DstShort)
	}

	mu, du := uartDevice(t)
	mu.Script = status(0, 0x1234)
	send(du)
	ms, ds := spiDevice(t)
	ms.Script = status(0, 0x1234)
	send(ds)

	for name, f := range map[string][]byte{"uart": mu.Received[0], "spi": ms.Received[0]} {
		got := fromExplicit(f)
		if got.dstEP != want.dstEP || got.srcEP != want.srcEP || got.profile != want.profile ||
			got.cluster != want.cluster || !bytes.Equal(got.payload, want.payload) {
			t.Errorf("%s: %+v, node sent %+v", name, got, want)
		}
		if !bytes.Equal(f[2:12], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x12, 0x34}) {
			t.Errorf("%s: addresses %x", name, f[2:12])
		}
	}
}

func TestSendMappingAndStatus(t *testing.T) {
	m, d := uartDevice(t)
	m.Script = status(0, 0x5678)
	ieee := [8]byte{0x00, 0x13, 0xA2, 0x00, 0x41, 0x00, 0x00, 0x01}

	req := pzigbee.DataRequest{Dst: pzigbee.UnicastIEEE(ieee), DstEndpoint: 2, SrcEndpoint: 3, ProfileID: 0x0104, ClusterID: 6,
		Options: pzigbee.TxNoRetry | pzigbee.TxAPSEncrypt, Payload: []byte{0x7E, 0x11}}
	if err := d.SendAPSData(&req); err != nil {
		t.Fatal(err)
	}
	f := m.Received[0]
	if !bytes.Equal(f[2:10], ieee[:]) || f[10] != 0xFF || f[11] != 0xFE || f[12] != 3 || f[19] != 0x21 || !bytes.Equal(f[20:], []byte{0x7E, 0x11}) {
		t.Fatalf("IEEE unicast frame %x", f)
	}
	if !req.Dst.Peer.HasShort || req.Dst.Peer.Short != 0x5678 {
		t.Fatalf("discovered short not written back: %+v", req.Dst.Peer)
	}

	if err := d.SendAPSData(&pzigbee.DataRequest{Dst: pzigbee.BroadcastTo(pzigbee.BroadcastRxOnWhenIdle), DstEndpoint: 0xFF}); err != nil {
		t.Fatal(err)
	}
	if f = m.Received[1]; !bytes.Equal(f[2:12], []byte{0, 0, 0, 0, 0, 0, 0xFF, 0xFF, 0xFF, 0xFD}) || f[12] != 0xE8 {
		t.Fatalf("broadcast frame %x", f)
	}

	// Group: multicast option and the group in the 16-bit field. (The host
	// node returns ErrUnsupported for the same request.)
	group := pzigbee.DataRequest{Dst: pzigbee.GroupDest(0xBEEF), DstEndpoint: 1}
	if err := d.SendAPSData(&group); err != nil {
		t.Fatal(err)
	}
	if f = m.Received[2]; f[10] != 0xBE || f[11] != 0xEF || f[19] != 0x08 {
		t.Fatalf("group frame %x", f)
	}
	nodeAPS := pzigbee.NewNodeAPS(pzigbee.NewNode(&pipe{}, aes.Software{}, pzigbee.DefaultNetworkConfig()))
	if err := nodeAPS.SendAPSData(&group); err != pzigbee.ErrUnsupported {
		t.Fatalf("node group send: %v", err)
	}

	m.Script = status(0x21, 0xFFFE) // network ACK failure
	if err := d.SendAPSData(&pzigbee.DataRequest{Dst: pzigbee.UnicastShort(1)}); err != pzigbee.ErrDeliveryFailed {
		t.Fatalf("failed delivery: %v", err)
	}

	m.Script = func(m *xbeetest.Module, f []byte) { m.Emit([]byte{xbee.FrameModemStatus, xbee.ModemStatusWatchdog}) }
	if err := d.SendAPSData(&pzigbee.DataRequest{Dst: pzigbee.UnicastShort(1)}); err != xbee.ErrModemReset {
		t.Fatalf("reset during send: %v", err)
	}

	m.Script = nil
	d.Timeout = 5 * time.Millisecond
	if err := d.SendAPSData(&pzigbee.DataRequest{Dst: pzigbee.UnicastShort(1)}); err != pzigbee.ErrTimeout {
		t.Fatalf("no status: %v", err)
	}
}

func explicitRx(src64 [8]byte, src16 uint16, srcEP, dstEP uint8, cluster, profile uint16, opts byte, data ...byte) []byte {
	f := []byte{xbee.FrameExplicitRxInd}
	f = append(f, src64[:]...)
	f = append(f, byte(src16>>8), byte(src16), srcEP, dstEP, byte(cluster>>8), byte(cluster), byte(profile>>8), byte(profile), opts)
	return append(f, data...)
}

func TestReceiveAndEndpoints(t *testing.T) {
	m, d := spiDevice(t)
	src := [8]byte{0x00, 0x13, 0xA2, 0x00, 0x41, 0x00, 0x00, 0x02}
	m.Emit(explicitRx(src, 0x2222, 1, 1, 6, 0x0104, 0x22, 0x01, 0x07, 0x02))
	var buf [16]byte
	ind, n, err := d.ReceiveAPSData(buf[:], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !ind.Src.HasIEEE || ind.Src.IEEE != src || !ind.Src.HasShort || ind.Src.Short != 0x2222 ||
		!ind.Broadcast || !ind.APSSecured || ind.HasLQI || ind.HasGroup || ind.ClusterID != 6 || !bytes.Equal(buf[:n], []byte{1, 7, 2}) {
		t.Fatalf("indication %+v %x", ind, buf[:n])
	}

	for _, sd := range []pzigbee.SimpleDescriptor{{Endpoint: 0xE3}, {Endpoint: 0xE8}, {Endpoint: 0}, {Endpoint: 5, ProfileID: DigiProfile}} {
		if err := d.RegisterEndpoint(sd); err != pzigbee.ErrInvalidEndpoint {
			t.Errorf("RegisterEndpoint(%+v): %v", sd, err)
		}
	}
	if err := d.RegisterEndpoint(pzigbee.SimpleDescriptor{Endpoint: 2, ProfileID: 0x0104}); err != nil {
		t.Fatal(err)
	}
	m.Emit(explicitRx(src, 0xFFFE, 1, 1, 6, 0x0104, 0, 0xAA))
	m.Emit(explicitRx(src, 0xFFFE, 1, 2, 6, 0x0104, 0, 0xBB))
	ind, n, err = d.ReceiveAPSData(buf[:], time.Second)
	if err != nil || ind.DstEndpoint != 2 || buf[0] != 0xBB || ind.Src.HasShort {
		t.Fatalf("filtered: %+v %x %v", ind, buf[:n], err)
	}
	m.Emit(explicitRx(src, 0x1, 1, 2, 6, 0x0104, 0, make([]byte, 20)...))
	if _, _, err := d.ReceiveAPSData(buf[:], time.Second); err != pzigbee.ErrShortBuffer {
		t.Fatalf("short buffer: %v", err)
	}
	if _, _, err := d.ReceiveAPSData(buf[:], 5*time.Millisecond); err != pzigbee.ErrTimeout {
		t.Fatalf("timeout: %v", err)
	}
}
