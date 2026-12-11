package mesh

import (
	"bytes"
	"encoding/hex"
	"sync"
	"testing"

	"pkg.si-go.dev/chip/core/hal/aes"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex decode %q: %v", s, err)
	}
	return b
}

// TestMeshSpecKeyDerivationVectors verifies S1, K2, K3, and K4 against the
// official Bluetooth Mesh Profile v1.0.1 Section 8.1.1-8.1.5 sample data.
func TestMeshSpecKeyDerivationVectors(t *testing.T) {
	// §8.1.1 s1("test") == b73cefbd641ef2ea598c2b6efb62f79c
	s1Out, err := S1(aes.Software{}, []byte("test"))
	if err != nil {
		t.Fatalf("S1: %v", err)
	}
	wantS1 := mustHex(t, "b73cefbd641ef2ea598c2b6efb62f79c")
	if !bytes.Equal(s1Out[:], wantS1) {
		t.Fatalf("S1(\"test\") = %x, want %x", s1Out, wantS1)
	}

	// §8.1.3 k2(NetKey = f7a2a44f8e8a8029064f173ddc1e2b00, P = 0x00)
	var netKey [16]byte
	copy(netKey[:], mustHex(t, "f7a2a44f8e8a8029064f173ddc1e2b00"))
	nid, encKey, privKey, err := K2(aes.Software{}, netKey, []byte{0x00})
	if err != nil {
		t.Fatalf("K2: %v", err)
	}
	if nid != 0x7F {
		t.Fatalf("K2 NID = 0x%02x, want 0x7f", nid)
	}
	wantEnc := mustHex(t, "9f589181a0f50de73c8070c7a6d27f46")
	wantPriv := mustHex(t, "4c715bd4a64b938f99b453351653124f")
	if !bytes.Equal(encKey[:], wantEnc) {
		t.Fatalf("K2 EncryptionKey = %x, want %x", encKey, wantEnc)
	}
	if !bytes.Equal(privKey[:], wantPriv) {
		t.Fatalf("K2 PrivacyKey = %x, want %x", privKey, wantPriv)
	}

	// §8.1.4 k3(NetKey) == ff046958233db014
	netID, err := K3(aes.Software{}, netKey)
	if err != nil {
		t.Fatalf("K3: %v", err)
	}
	wantNetID := mustHex(t, "ff046958233db014")
	if !bytes.Equal(netID[:], wantNetID) {
		t.Fatalf("K3 NetworkID = %x, want %x", netID, wantNetID)
	}

	// §8.1.5 k4(AppKey = 3216d1509884b533248541792b877f98) == 0x38
	var appKey [16]byte
	copy(appKey[:], mustHex(t, "3216d1509884b533248541792b877f98"))
	aid, err := K4(aes.Software{}, appKey)
	if err != nil {
		t.Fatalf("K4: %v", err)
	}
	if aid != 0x38 {
		t.Fatalf("K4 AID = 0x%02x, want 0x38", aid)
	}
}

type memBearer struct {
	mu     sync.Mutex
	frames []struct {
		adType  uint8
		payload []byte
	}
}

func (m *memBearer) SendAD(adType uint8, payload []byte) error {
	cp := make([]byte, len(payload))
	copy(cp, payload)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frames = append(m.frames, struct {
		adType  uint8
		payload []byte
	}{adType, cp})
	return nil
}

func TestMeshUnsegmentedSegmentedRelayAndBeacon(t *testing.T) {
	var netKey, appKey, devKeyA, devKeyB, devKeyR [16]byte
	copy(netKey[:], mustHex(t, "7dd7364cd842ad18c17c2b820c84c3d6"))
	copy(appKey[:], mustHex(t, "63964771734fbd76e3b40519d1d94a48"))
	devKeyA[0] = 0xAA
	devKeyB[0] = 0xBB
	devKeyR[0] = 0xCC

	const ivIndex = uint32(0x12345678)

	txBearer := &memBearer{}
	relayBearer := &memBearer{}

	nodeA := NewNode(txBearer, aes.Software{})
	nodeRelay := NewNode(relayBearer, aes.Software{})
	nodeB := NewNode(NoopBearer{}, aes.Software{})

	if err := nodeA.Provision(netKey, devKeyA, ivIndex, 0x1201); err != nil {
		t.Fatal(err)
	}
	if err := nodeRelay.Provision(netKey, devKeyR, ivIndex, 0x1202); err != nil {
		t.Fatal(err)
	}
	if err := nodeB.Provision(netKey, devKeyB, ivIndex, 0x1203); err != nil {
		t.Fatal(err)
	}
	_ = nodeA.AddAppKey(0, appKey)
	_ = nodeB.AddAppKey(0, appKey)
	_ = nodeB.Subscribe(0xC001)

	var got []AccessMessage
	nodeB.SetAccessHandler(func(msg AccessMessage) {
		got = append(got, msg)
	})

	// 1. Unsegmented Generic OnOff Set to group 0xC001, relayed via nodeRelay -> nodeB.
	if err := nodeA.SendGenericOnOff(0, 0xC001, true, 0x42, true); err != nil {
		t.Fatalf("SendGenericOnOff: %v", err)
	}
	if len(txBearer.frames) != 1 || txBearer.frames[0].adType != ADTypeMeshMessage {
		t.Fatalf("expected 1 ADTypeMeshMessage frame, got %d", len(txBearer.frames))
	}

	if err := nodeRelay.HandleNetworkPDU(txBearer.frames[0].payload); err != nil {
		t.Fatalf("relay HandleNetworkPDU: %v", err)
	}
	if len(relayBearer.frames) != 1 {
		t.Fatalf("expected nodeRelay to relay 1 PDU, got %d", len(relayBearer.frames))
	}

	if err := nodeB.HandleNetworkPDU(relayBearer.frames[0].payload); err != nil {
		t.Fatalf("nodeB HandleNetworkPDU: %v", err)
	}
	if len(got) != 1 || got[0].Opcode != OpcodeGenericOnOffSet || !bytes.Equal(got[0].Params, []byte{1, 0x42}) {
		t.Fatalf("unexpected delivered message: %+v", got)
	}
	if got[0].TTL != DefaultTTL-1 {
		t.Fatalf("relayed TTL = %d, want %d", got[0].TTL, DefaultTTL-1)
	}

	// Verify Replay Protection rejects the original un-relayed copy with same SEQ.
	if err := nodeB.HandleNetworkPDU(txBearer.frames[0].payload); err != ErrReplay {
		t.Fatalf("expected ErrReplay, got %v", err)
	}

	// 2. Segmented 3-byte vendor opcode + 30-byte payload (> 11 bytes -> 3 segments).
	txBearer.frames = nil
	bigPayload := bytes.Repeat([]byte("SiGoMesh!"), 3) // 27 bytes + 3B opcode = 30B
	if err := nodeA.PublishAccess(0, 0x1203, 0xC00059, bigPayload); err != nil {
		t.Fatalf("PublishAccess segmented: %v", err)
	}
	if len(txBearer.frames) != 3 {
		t.Fatalf("expected 3 segments, got %d", len(txBearer.frames))
	}
	for i, f := range txBearer.frames {
		err := nodeB.HandleNetworkPDU(f.payload)
		if i < 2 && err != ErrIncompleteSeg {
			t.Fatalf("seg %d: expected ErrIncompleteSeg, got %v", i, err)
		}
		if i == 2 && err != nil {
			t.Fatalf("final seg: %v", err)
		}
	}
	if len(got) != 2 || got[1].Opcode != 0xC00059 || !bytes.Equal(got[1].Params, bigPayload) {
		t.Fatalf("segmented message mismatch: %+v", got)
	}

	// 3. Secure Network Beacon build & verify.
	nk := nodeA.NetworkKeys()
	var beacon [22]byte
	bOut, err := BuildSecureNetworkBeacon(aes.Software{}, &nk, false, true, ivIndex, beacon[:])
	if err != nil {
		t.Fatalf("BuildSecureNetworkBeacon: %v", err)
	}
	ivGot, kr, ivu, err := VerifySecureNetworkBeacon(aes.Software{}, &nk, bOut)
	if err != nil || ivGot != ivIndex || kr || !ivu {
		t.Fatalf("VerifySecureNetworkBeacon: iv=0x%x kr=%v ivu=%v err=%v", ivGot, kr, ivu, err)
	}

	// 4. PB-ADV Transaction Start PDU + CRC-8 FCS.
	var pb [31]byte
	outPB, err := BuildPBAdvTransactionStart(0xCAFEBABE, 1, []byte{0x00, 0x05}, pb[:])
	if err != nil || len(outPB) != 11 {
		t.Fatalf("BuildPBAdvTransactionStart: len=%d err=%v", len(outPB), err)
	}
}
