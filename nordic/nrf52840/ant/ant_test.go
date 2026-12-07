package ant

import (
	"testing"
	"time"
)

func TestANTChannelIDWildcardAndExtendedNumber(t *testing.T) {
	master := ChannelID{
		DeviceNumber:     0x3456,
		DeviceType:       120,  // ANT+ Heart Rate Monitor
		TransmissionType: 0x51, // Upper nibble 0x5 -> 20-bit DeviceNumber 0x53456
	}
	if got := master.ExtendedDeviceNumber(); got != 0x53456 {
		t.Fatalf("ExtendedDeviceNumber = 0x%x, want 0x53456", got)
	}

	// Wildcard Slave (0, 120, 0) matches any HRM Master.
	wildcardHRM := ChannelID{DeviceNumber: 0, DeviceType: 120, TransmissionType: 0}
	if !wildcardHRM.Matches(master) {
		t.Fatal("expected wildcardHRM to match master")
	}
	wrongType := ChannelID{DeviceNumber: 0, DeviceType: 121, TransmissionType: 0}
	if wrongType.Matches(master) {
		t.Fatal("expected wrongType not to match master")
	}
}

func TestANTBurstSequenceAndWireCodec(t *testing.T) {
	// Verify ANT 3-bit burst sequence state machine for a 5-packet burst:
	// 0: 0x00, 1: 0x20, 2: 0x40, 3: 0x60, 4: 0x20|0x80 = 0xA0.
	want := []uint8{0x00, 0x20, 0x40, 0x60, 0xA0}
	for i, w := range want {
		if got := NextBurstSequence(i, len(want)); got != w {
			t.Fatalf("pkt %d: NextBurstSequence = 0x%02x, want 0x%02x", i, got, w)
		}
	}

	if d := PeriodToDuration(8192); d != 250*time.Millisecond {
		t.Fatalf("PeriodToDuration(8192) = %v, want 250ms", d)
	}

	id := ChannelID{DeviceNumber: 0x1234, DeviceType: 0x78, TransmissionType: 0x05}
	inPayload := [8]byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
	var wire [WireFrameSize]byte
	if _, err := EncodeWireFrame(id, DataBroadcast, 7, inPayload, wire[:]); err != nil {
		t.Fatalf("EncodeWireFrame: %v", err)
	}
	gotID, gotType, gotSeq, gotPayload, err := DecodeWireFrame(wire[:])
	if err != nil {
		t.Fatalf("DecodeWireFrame: %v", err)
	}
	if gotID != id || gotType != DataBroadcast || gotSeq != 7 || gotPayload != inPayload {
		t.Fatalf("round-trip mismatch: id=%+v type=0x%x seq=%d payload=%x", gotID, gotType, gotSeq, gotPayload)
	}
}
