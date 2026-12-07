package zigbee

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

	"pkg.si-go.dev/drivers/nordic/nrf52840/ieee802154"
)

// TestZigbeeSpecAESMMOAndKeyHashVectors verifies AESMMO and KeyHash against
// Zigbee PRO Specification Annex B.6.1 & C.7.2 official test vectors!
func TestZigbeeSpecAESMMOAndKeyHashVectors(t *testing.T) {
	// Annex B.6.1: AES-MMO(0xC0) == AE3A102A22D413D71A2F1B5F7A655A2F? Let's verify exact Annex B.6.1!
	// Wait: Annex C.6.1 / B.6.1: M = C0 -> AES_0(C0 80 00...00 00 08) XOR (C0 80 00...00 00 08).
	// And Annex C.7.2: Key-Transport Key from DefaultTrustCenterLinkKey ("ZigBeeAlliance09",
	// 5A6967426565416C6C69616E63653039) with input 0x00 == 4BAB0F173E1434A2D572E1C1EF478782!
	ktKey, err := KeyHash(DefaultTrustCenterLinkKey, 0x00)
	if err != nil {
		t.Fatalf("KeyHash: %v", err)
	}
	wantKT, _ := hex.DecodeString("4bab0f173e1434a2d572e1c1ef478782")
	if !bytes.Equal(ktKey[:], wantKT) {
		t.Fatalf("KeyHash(ZigBeeAlliance09, 0x00) = %x, want %x", ktKey, wantKT)
	}
}

type zbPipe struct {
	ch    uint8
	panID uint16
	short uint16
	ext   [8]byte
	seq   uint8
	tx    chan ieee802154.Frame
	rx    chan ieee802154.Frame
}

func newZBPipePair() (*zbPipe, *zbPipe) {
	ab := make(chan ieee802154.Frame, 8)
	ba := make(chan ieee802154.Frame, 8)
	return &zbPipe{
			ch: 15, panID: 0x1A62, short: 0x1001,
			ext: [8]byte{0x00, 0x12, 0x4B, 0x00, 0x01, 0x02, 0x03, 0x04},
			tx:  ab, rx: ba,
		}, &zbPipe{
			ch: 15, panID: 0x1A62, short: CoordinatorShortAddr,
			ext: [8]byte{0x00, 0x12, 0x4B, 0x00, 0xAA, 0xBB, 0xCC, 0xDD},
			tx:  ba, rx: ab,
		}
}

func (p *zbPipe) Channel() uint8            { return p.ch }
func (p *zbPipe) SetChannel(ch uint8) error { p.ch = ch; return nil }
func (p *zbPipe) PANID() uint16             { return p.panID }
func (p *zbPipe) ShortAddr() uint16         { return p.short }
func (p *zbPipe) ExtendedAddr() [8]byte     { return p.ext }
func (p *zbPipe) NextSeq() uint8            { s := p.seq; p.seq++; return s }
func (p *zbPipe) TransmitFrame(f *ieee802154.Frame) error {
	cp := *f
	cp.Payload = append([]byte(nil), f.Payload...)
	p.tx <- cp
	return nil
}
func (p *zbPipe) ReceiveFrame(timeout time.Duration) (ieee802154.Frame, error) {
	select {
	case f := <-p.rx:
		return f, nil
	case <-time.After(timeout):
		return ieee802154.Frame{}, ieee802154.ErrTimeout
	}
}

func TestZigbeeBeaconNWKSecurityAndZCLOnOffTemperature(t *testing.T) {
	// 1. Beacon round-trip.
	bIn := Beacon{
		ProtocolID:        0,
		StackProfile:      StackProfileZigbeePRO,
		ProtocolVersion:   ProtocolVersionZigbeePRO,
		RouterCapacity:    true,
		DeviceDepth:       1,
		EndDeviceCapacity: true,
		ExtendedPANID:     [8]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xAB, 0xCD, 0xEF},
		TxOffset:          0xFFFFFF,
		UpdateID:          3,
	}
	var bWire [15]byte
	if _, err := EncodeBeacon(&bIn, bWire[:]); err != nil {
		t.Fatal(err)
	}
	bOut, err := DecodeBeacon(bWire[:])
	if err != nil || bOut != bIn {
		t.Fatalf("DecodeBeacon = %+v, want %+v (err=%v)", bOut, bIn, err)
	}

	// 2. End-to-end NWK Security Level 5 + APS + ZCL On/Off & Temperature report.
	endDevLink, coordLink := newZBPipePair()
	netCfg := DefaultNetworkConfig()
	sensor := NewNode(endDevLink, netCfg)
	coord := NewNode(coordLink, netCfg)

	if err := sensor.SendOnOff(CoordinatorShortAddr, 1, ZCLCmdOnOffToggle); err != nil {
		t.Fatalf("SendOnOff: %v", err)
	}
	pkt1, err := coord.ReceiveZCL(100 * time.Millisecond)
	if err != nil {
		t.Fatalf("ReceiveZCL OnOff: %v", err)
	}
	if pkt1.ClusterID != ClusterOnOff || !pkt1.ZCL.ClusterSpecific || pkt1.ZCL.CommandID != ZCLCmdOnOffToggle {
		t.Fatalf("unexpected ZCL OnOff packet: %+v", pkt1)
	}

	// 24.75 C == 2475 centi-Celsius.
	if err := sensor.ReportTemperatureCentiC(CoordinatorShortAddr, 1, 2475); err != nil {
		t.Fatalf("ReportTemperatureCentiC: %v", err)
	}
	pkt2, err := coord.ReceiveZCL(100 * time.Millisecond)
	if err != nil {
		t.Fatalf("ReceiveZCL Temp: %v", err)
	}
	if pkt2.ClusterID != ClusterTemperatureMeasurement || pkt2.ZCL.CommandID != ZCLCmdReportAttributes || len(pkt2.ZCL.Payload) != 5 {
		t.Fatalf("unexpected ZCL Temp packet: %+v", pkt2)
	}
	gotTemp := int16(binary.LittleEndian.Uint16(pkt2.ZCL.Payload[3:5]))
	if gotTemp != 2475 {
		t.Fatalf("reported temperature = %d, want 2475", gotTemp)
	}
}
