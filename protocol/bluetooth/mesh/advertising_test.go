package mesh

import (
	"pkg.si-go.dev/chip/core/hal/aes"
	"sync"
	"testing"
	"time"
)

// lockingBearer mimics RadioBearer: SendAD and the receive path share one
// mutex, so dispatching under that mutex would deadlock.
type lockingBearer struct {
	mu   sync.Mutex
	sent int
}

func (b *lockingBearer) SendAD(adType uint8, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent++
	return nil
}

// receive copies an advertisement under the lock and dispatches it after
// releasing the lock, as RadioBearer.Poll does.
func (b *lockingBearer) receive(node *Node[*lockingBearer, aes.Software], adv []byte) int {
	var pdu [MaxAdvertisingPDU]byte
	b.mu.Lock()
	n := copy(pdu[:], adv)
	b.mu.Unlock()
	return node.HandleAdvertisingPDU(pdu[:n])
}

func meshAdvPDU(body []byte) []byte {
	adLen := 2 + len(body)
	pdu := []byte{0x42, byte(6 + adLen), 1, 2, 3, 4, 5, 0xC6, byte(1 + len(body)), ADTypeMeshMessage}
	return append(pdu, body...)
}

func TestDispatchAdvertisingAllowsSendOnSameBearer(t *testing.T) {
	netKey := [16]byte{0x7d, 0xd7, 0x36, 0x4c, 0xd8, 0x42, 0xad, 0x18, 0xc1, 0x7c, 0x2b, 0x82, 0x0c, 0x84, 0xc3, 0xd6}
	appKey := [16]byte{0x63, 0x96, 0x47, 0x71, 0x73, 0x4f, 0xbd, 0x76, 0xe3, 0xb4, 0x05, 0x19, 0xd1, 0xd9, 0x4a, 0x48}

	sender := goldenNewNode(&memBearer{})
	if err := sender.Provision(netKey, [16]byte{1}, 0, 0x0005); err != nil {
		t.Fatal(err)
	}
	if err := sender.AddAppKey(0, appKey); err != nil {
		t.Fatal(err)
	}

	bearer := &lockingBearer{}
	node := newLockingNode(bearer)
	if err := node.Provision(netKey, [16]byte{2}, 0, 0x0003); err != nil {
		t.Fatal(err)
	}
	if err := node.AddAppKey(0, appKey); err != nil {
		t.Fatal(err)
	}
	node.SetAccessHandler(func(msg AccessMessage) {
		// Reply from inside the callback: transmits on the same bearer.
		_ = node.SendGenericOnOff(0, msg.Src, true, 1, false)
	})

	var pdus [MaxSegmentsPerMsg][MaxNetworkPDULen]byte
	var lens [MaxSegmentsPerMsg]uint8
	cases := []struct {
		name string
		dst  uint16
	}{
		{"relay", 0x1201},
		{"access-callback", 0x0003},
	}
	for _, tc := range cases {
		count, err := sender.PackAccessPDUs(0, false, tc.dst, 5, 0x8202, []byte{1, 7}, pdus[:], lens[:])
		if err != nil || count != 1 {
			t.Fatalf("%s: PackAccessPDUs count=%d err=%v", tc.name, count, err)
		}
		before := bearer.sent
		done := make(chan int, 1)
		go func() { done <- bearer.receive(node, meshAdvPDU(pdus[0][:lens[0]])) }()
		select {
		case accepted := <-done:
			if accepted != 1 {
				t.Fatalf("%s: accepted %d PDUs, want 1", tc.name, accepted)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s: dispatch deadlocked against the bearer lock", tc.name)
		}
		if bearer.sent <= before {
			t.Fatalf("%s: node did not transmit on the bearer", tc.name)
		}
	}
}
