package mesh

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
)

func TestNodeAccessAndGenericOnOff(t *testing.T) {
	var netKey, appKey [16]byte
	copy(netKey[:], mustHex(t, "7dd7364cd842ad18c17c2b820c84c3d6"))
	copy(appKey[:], mustHex(t, "63964771734fbd76e3b40519d1d94a48"))
	tx := &memBearer{}
	a := NewNode(tx, aes.Software{})
	b := NewNode(NoopBearer{}, aes.Software{})
	if err := a.Provision(netKey, [16]byte{0xAA}, 0, 0x0101); err != nil {
		t.Fatal(err)
	}
	if err := b.Provision(netKey, [16]byte{0xBB}, 0, 0x0102); err != nil {
		t.Fatal(err)
	}
	_ = a.AddAppKey(0, appKey)
	_ = b.AddAppKey(0, appKey)
	sendA := NewNodeAccess(a)
	recvB := NewNodeAccess(b)

	flush := func() {
		tx.mu.Lock()
		frames := tx.frames
		tx.frames = nil
		tx.mu.Unlock()
		for _, f := range frames {
			_ = b.HandleNetworkPDU(f.payload)
		}
	}

	onoff := NewGenericOnOff(sendA, 0)
	if err := onoff.SetOnOff(0x0102, true, 9, &Transition{Time: 0x41, Delay: 2}, false); err != nil {
		t.Fatal(err)
	}
	flush()
	var buf [16]byte
	rx, n, err := recvB.ReceiveAccess(buf[:], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if rx.Opcode != OpcodeGenericOnOffSetUnack || rx.Src != 0x0101 || rx.Dst != 0x0102 || !bytes.Equal(buf[:n], []byte{1, 9, 0x41, 2}) {
		t.Fatalf("rx %+v %x", rx, buf[:n])
	}

	// A segmented app-key message.
	big := bytes.Repeat([]byte{0x5A}, 40)
	if err := sendA.SendAccess(&AccessTx{Dst: 0x0102, TTL: DefaultTTLValue, Opcode: 0x8204, Params: big}); err != nil {
		t.Fatal(err)
	}
	flush()
	var large [64]byte
	if rx, n, err = recvB.ReceiveAccess(large[:], time.Second); err != nil || !bytes.Equal(large[:n], big) || rx.Opcode != 0x8204 {
		t.Fatalf("segmented: %+v %v", rx, err)
	}

	if err := sendA.SendAccess(&AccessTx{Virtual: true}); err != ErrUnsupported {
		t.Fatalf("virtual: %v", err)
	}

	// Bounded queue: overflow is reported once, then the queue drains.
	for i := 0; i < accessQueueLen+2; i++ {
		_ = onoff.SetOnOff(0x0102, i%2 == 0, uint8(i), nil, false)
	}
	flush()
	if _, _, err := recvB.ReceiveAccess(buf[:], time.Second); err != ErrQueueOverflow {
		t.Fatalf("overflow: %v", err)
	}
	for i := 0; i < accessQueueLen; i++ {
		if _, _, err := recvB.ReceiveAccess(buf[:], time.Second); err != nil {
			t.Fatalf("drain %d: %v", i, err)
		}
	}
	_ = onoff.SetOnOff(0x0102, true, 99, nil, false)
	flush()
	if _, _, err := recvB.ReceiveAccess(buf[:1], time.Second); err != ErrShortBuffer {
		t.Fatalf("short buffer: %v", err)
	}
	if _, _, err := recvB.ReceiveAccess(buf[:], 10*time.Millisecond); err != ErrTimeout {
		t.Fatalf("timeout: %v", err)
	}
}
