package zigbee

import (
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
)

func TestNodeAPSAndClient(t *testing.T) {
	aLink, bLink := newZBPipePair()
	cfg := DefaultNetworkConfig()
	a := NewNodeAPS(NewNode(aLink, aes.Software{}, cfg))
	b := NewNodeAPS(NewNode(bLink, aes.Software{}, cfg))
	client := NewClient(a)

	if err := client.SendOnOff(UnicastShort(bLink.ShortAddr()), 1, ZCLCmdOnOffToggle); err != nil {
		t.Fatal(err)
	}
	var buf [32]byte
	ind, n, err := b.ReceiveAPSData(buf[:], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if ind.ProfileID != ProfileHomeAutomation || ind.ClusterID != ClusterOnOff || ind.DstEndpoint != 1 ||
		ind.SrcEndpoint != cfg.Endpoint || !ind.Src.HasShort || ind.Src.Short != aLink.ShortAddr() || ind.Broadcast {
		t.Fatalf("indication %+v", ind)
	}
	zcl, err := DecodeZCLFrame(buf[:n])
	if err != nil || zcl.CommandID != ZCLCmdOnOffToggle || zcl.SeqNum != 1 {
		t.Fatalf("zcl %+v %v", zcl, err)
	}

	// Broadcast with an explicit source endpoint.
	req := DataRequest{Dst: BroadcastTo(BroadcastRxOnWhenIdle), DstEndpoint: 0xFF, SrcEndpoint: 7,
		ProfileID: ProfileHomeAutomation, ClusterID: 6, Payload: []byte{1, 2}}
	if err := a.SendAPSData(&req); err != nil {
		t.Fatal(err)
	}
	if ind, _, err = b.ReceiveAPSData(buf[:], time.Second); err != nil || !ind.Broadcast || ind.SrcEndpoint != 7 {
		t.Fatalf("broadcast %+v %v", ind, err)
	}

	// What the host node cannot do.
	for name, r := range map[string]DataRequest{
		"group":      {Dst: GroupDest(0x1234)},
		"aps crypto": {Dst: UnicastShort(1), Options: TxAPSEncrypt},
		"ieee only":  {Dst: UnicastIEEE([8]byte{1})},
		"bad bcast":  {Dst: BroadcastTo(0x1234)},
	} {
		if err := a.SendAPSData(&r); err != ErrUnsupported {
			t.Errorf("%s: %v, want ErrUnsupported", name, err)
		}
	}

	// Endpoint filter and registration bounds.
	if err := b.RegisterEndpoint(SimpleDescriptor{Endpoint: 2}); err != nil {
		t.Fatal(err)
	}
	if err := b.RegisterEndpoint(SimpleDescriptor{Endpoint: 0}); err != ErrInvalidEndpoint {
		t.Fatalf("endpoint 0: %v", err)
	}
	_ = client.SendOnOff(UnicastShort(bLink.ShortAddr()), 1, ZCLCmdOnOffOn)
	_ = client.SendOnOff(UnicastShort(bLink.ShortAddr()), 2, ZCLCmdOnOffOff)
	if ind, _, err = b.ReceiveAPSData(buf[:], time.Second); err != nil || ind.DstEndpoint != 2 {
		t.Fatalf("filtered: %+v %v", ind, err)
	}

	_ = a.SendAPSData(&DataRequest{Dst: UnicastShort(bLink.ShortAddr()), DstEndpoint: 2, Payload: make([]byte, 40)})
	if _, _, err := b.ReceiveAPSData(buf[:8], time.Second); err != ErrShortBuffer {
		t.Fatalf("short buffer: %v", err)
	}
	if _, _, err := b.ReceiveAPSData(buf[:], 10*time.Millisecond); err != ErrTimeout {
		t.Fatalf("timeout: %v", err)
	}
}
