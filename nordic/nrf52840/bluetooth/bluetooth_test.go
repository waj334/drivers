package bluetooth

import (
	"bytes"
	"testing"
)

func TestCSA2BluetoothSpecVectors(t *testing.T) {
	// Bluetooth Core Spec v5.4 Vol 6, Part C, Section 3.1 Sample Data 1:
	// Access Address = 0x8E89BED6 -> channelIdentifier = 0x8E89 ^ 0xBED6 = 0x305F
	// All 37 data channels used: chMap = {0xFF, 0xFF, 0xFF, 0xFF, 0x1F}
	// Event counters 0..3 -> channels 25, 20, 6, 21.
	chID := uint16(0x305F)
	allUsed := [5]byte{0xFF, 0xFF, 0xFF, 0xFF, 0x1F}
	wantAll := [4]uint8{25, 20, 6, 21}
	for ctr, want := range wantAll {
		got := CSA2Channel(uint16(ctr), chID, allUsed)
		if got != want {
			t.Fatalf("CSA2Channel(allUsed, ctr=%d) = %d, want %d", ctr, got, want)
		}
	}

	// Sample Data 2: 9 used channels {9, 10, 21, 22, 23, 33, 34, 35, 36}
	// chMap = {0x00, 0x06, 0xE0, 0x00, 0x1E}
	// Event counters 6..8 -> channels 23, 9, 34.
	map2 := [5]byte{0x00, 0x06, 0xE0, 0x00, 0x1E}
	cases2 := []struct {
		ctr  uint16
		want uint8
	}{
		{6, 23},
		{7, 9},
		{8, 34},
	}
	for _, tc := range cases2 {
		got := CSA2Channel(tc.ctr, chID, map2)
		if got != tc.want {
			t.Fatalf("CSA2Channel(map2, ctr=%d) = %d, want %d", tc.ctr, got, tc.want)
		}
	}
}

func TestAuxPtrRoundTripAndAdvReportParsing(t *testing.T) {
	raw := EncodeAuxPtr(17, 1200, PHY2M)
	ch, off, phy := DecodeAuxPtr(raw)
	if ch != 17 || off != 1200 || phy != PHY2M {
		t.Fatalf("DecodeAuxPtr = (%d, %d, %d), want (17, 1200, PHY2M)", ch, off, phy)
	}

	ad := BuildAdvData(ADFlagLEGeneralDiscoverable|ADFlagBREDRNotSupported, "SiGo-nRF52840")
	var evt [64]byte
	evt[0] = EventLEMeta
	evt[1] = byte(12 + len(ad))
	evt[2] = LESubeventAdvertisingReport
	evt[3] = 1
	evt[4] = 0x00
	evt[5] = byte(AddrRandom)
	leAddr := [6]byte{0xC3, 0xD2, 0xC5, 0x3A, 0x8A, 0xCF}
	copy(evt[6:12], leAddr[:])
	evt[12] = byte(len(ad))
	copy(evt[13:13+len(ad)], ad)
	rssi := int8(-38)
	evt[13+len(ad)] = byte(rssi)

	var got AdvReport
	ok := ParseAdvReports(evt[:14+len(ad)], func(r AdvReport) { got = r })
	if !ok {
		t.Fatal("ParseAdvReports returned false")
	}
	wantAddr := [6]byte{0xCF, 0x8A, 0x3A, 0xC5, 0xD2, 0xC3}
	if got.Addr != wantAddr || got.RSSI != -38 || got.LocalName() != "SiGo-nRF52840" || !bytes.Equal(got.Data, ad) {
		t.Fatalf("unexpected AdvReport: %+v name=%q", got, got.LocalName())
	}
}
