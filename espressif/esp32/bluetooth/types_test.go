package bluetooth

import (
	"bytes"
	"testing"
)

func TestBuildAdvDataAndLocalName(t *testing.T) {
	ad := BuildAdvData(ADFlagLEGeneralDiscoverable|ADFlagBREDRNotSupported, "SiGo-ESP32C3")
	if len(ad) > 31 {
		t.Fatalf("BuildAdvData length %d exceeds 31 bytes", len(ad))
	}
	wantPrefix := []byte{2, ADTypeFlags, ADFlagLEGeneralDiscoverable | ADFlagBREDRNotSupported}
	if !bytes.HasPrefix(ad, wantPrefix) {
		t.Fatalf("BuildAdvData missing flags prefix: got %x", ad)
	}
	r := AdvReport{Data: ad}
	if got := r.LocalName(); got != "SiGo-ESP32C3" {
		t.Fatalf("LocalName() = %q, want %q", got, "SiGo-ESP32C3")
	}

	// Verify truncation to 31 bytes produces ADTypeShortenedLocalName.
	longName := "SiGo-ESP32C3-Very-Long-Device-Name-Exceeding-31-Bytes"
	longAD := BuildAdvData(ADFlagLEGeneralDiscoverable, longName)
	if len(longAD) != 31 {
		t.Fatalf("truncated BuildAdvData length = %d, want 31", len(longAD))
	}
	if longAD[4] != ADTypeShortenedLocalName {
		t.Fatalf("AD type = %#x, want ADTypeShortenedLocalName (%#x)", longAD[4], ADTypeShortenedLocalName)
	}
	wantShort := longName[:26]
	if got := (AdvReport{Data: longAD}).LocalName(); got != wantShort {
		t.Fatalf("shortened LocalName() = %q, want %q", got, wantShort)
	}
}

func TestParseAdvReportsLegacyAndExtended(t *testing.T) {
	ad := BuildAdvData(ADFlagLEGeneralDiscoverable|ADFlagBREDRNotSupported, "SiGo-Peer")

	// Legacy LE Advertising Report (0x3E, subevent 0x02), address 58:CF:79:E3:F1:72 (LE order on wire).
	pkt := make([]byte, 0, 16+len(ad))
	pkt = append(pkt,
		EventLEMeta,
		byte(2+10+len(ad)),
		LESubeventAdvertisingReport,
		1, // num_reports
		uint8(AdvInd),
		uint8(AddrPublic),
		0x72, 0xF1, 0xE3, 0x79, 0xCF, 0x58,
		byte(len(ad)),
	)
	pkt = append(pkt, ad...)
	rssi42 := int8(-42)
	pkt = append(pkt, byte(rssi42))

	var got []AdvReport
	if !ParseAdvReports(pkt, func(r AdvReport) { got = append(got, r) }) {
		t.Fatal("ParseAdvReports returned false for legacy LE Advertising Report")
	}
	if len(got) != 1 {
		t.Fatalf("got %d reports, want 1", len(got))
	}
	wantAddr := [6]byte{0x58, 0xCF, 0x79, 0xE3, 0xF1, 0x72}
	if got[0].Addr != wantAddr || got[0].RSSI != -42 || got[0].LocalName() != "SiGo-Peer" {
		t.Fatalf("unexpected legacy report: %+v name=%q", got[0], got[0].LocalName())
	}

	// Extended LE Advertising Report (0x3E, subevent 0x0D).
	rssi29 := int8(-29)
	ext := make([]byte, 0, 28+len(ad))
	ext = append(ext,
		EventLEMeta,
		byte(2+24+len(ad)),
		LESubeventExtendedAdvertisingReport,
		1,          // num_reports
		0x13, 0x00, // Event_Type
		uint8(AddrRandom),
		0x44, 0x91, 0x15, 0xC1, 0xCD, 0x28,
		0x01,         // Primary_PHY (1M)
		0x00,         // Secondary_PHY
		0x00,         // SID
		0x09,         // Tx_Power
		byte(rssi29), // RSSI
		0x00, 0x00,             // Periodic_Adv_Interval
		0x00,                   // Direct_Addr_Type
		0, 0, 0, 0, 0, 0,       // Direct_Addr
		byte(len(ad)),
	)
	ext = append(ext, ad...)

	got = got[:0]
	if !ParseAdvReports(ext, func(r AdvReport) { got = append(got, r) }) {
		t.Fatal("ParseAdvReports returned false for extended LE Advertising Report")
	}
	if len(got) != 1 {
		t.Fatalf("got %d extended reports, want 1", len(got))
	}
	wantExtAddr := [6]byte{0x28, 0xCD, 0xC1, 0x15, 0x91, 0x44}
	if got[0].Addr != wantExtAddr || got[0].AddrType != AddrRandom || got[0].RSSI != -29 || got[0].LocalName() != "SiGo-Peer" {
		t.Fatalf("unexpected extended report: %+v name=%q", got[0], got[0].LocalName())
	}
}

func TestErrorFormattingAndPowerMapping(t *testing.T) {
	err := &Error{Opcode: OpLESetAdvertisingEnable, Status: 0x0C}
	if got, want := err.Error(), "bluetooth: command 0x200a failed: status 0x0c"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if TxPowerDefault.espPowerIndex() != 11 || TxPowerN15.espPowerIndex() != 3 || TxPowerP20.espPowerIndex() != 15 {
		t.Fatal("unexpected TxPower espPowerIndex mapping")
	}
}
