package ipc

import (
	"context"
	"sync"
	"testing"
	"time"
	"unsafe"
)

type mockDoorbellPair struct {
	mu      sync.Mutex
	fnA     func(unsafe.Pointer)
	ctxA    unsafe.Pointer
	fnB     func(unsafe.Pointer)
	ctxB    unsafe.Pointer
	notifyA int
	notifyB int
}

type mockDoorbellEnd struct {
	pair  *mockDoorbellPair
	isEndB bool
}

func (e *mockDoorbellEnd) Notify() {
	e.pair.mu.Lock()
	var fn func(unsafe.Pointer)
	var ctx unsafe.Pointer
	if e.isEndB {
		e.pair.notifyA++
		fn, ctx = e.pair.fnA, e.pair.ctxA
	} else {
		e.pair.notifyB++
		fn, ctx = e.pair.fnB, e.pair.ctxB
	}
	e.pair.mu.Unlock()
	if fn != nil {
		fn(ctx)
	}
}

func (e *mockDoorbellEnd) SetHandler(fn func(unsafe.Pointer), ctx unsafe.Pointer) {
	e.pair.mu.Lock()
	defer e.pair.mu.Unlock()
	if e.isEndB {
		e.pair.fnB = fn
		e.pair.ctxB = ctx
	} else {
		e.pair.fnA = fn
		e.pair.ctxA = ctx
	}
}

type sampleMsg struct {
	Seq     uint32
	Core    uint16
	Command uint16
	Payload uint64
}

func TestRingWrapAroundAndZeroAlloc(t *testing.T) {
	var shared SharedRing16[sampleMsg]
	var tx, rx Ring[sampleMsg]

	if err := tx.InitProducer(&shared.Header, shared.Slots[:]); err != nil {
		t.Fatalf("InitProducer: %v", err)
	}
	if !rx.Attach(&shared.Header, shared.Slots[:]) {
		t.Fatal("Attach returned false")
	}

	allocs := testing.AllocsPerRun(200, func() {
		for i := uint32(0); i < 16; i++ {
			if !tx.TryPush(sampleMsg{Seq: i, Payload: uint64(i) * 7}) {
				t.Fatalf("TryPush failed at %d", i)
			}
		}
		if tx.TryPush(sampleMsg{Seq: 99}) {
			t.Fatal("expected full ring to reject TryPush")
		}
		for i := uint32(0); i < 16; i++ {
			got, ok := rx.TryPop()
			if !ok || got.Seq != i || got.Payload != uint64(i)*7 {
				t.Fatalf("TryPop(%d) = (%+v, %v)", i, got, ok)
			}
		}
		if _, ok := rx.TryPop(); ok {
			t.Fatal("expected empty ring")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocations per run, got %v", allocs)
	}
}

func TestChannelConcurrentBackpressureAndClose(t *testing.T) {
	var shared SharedRing16[sampleMsg]
	pair := &mockDoorbellPair{}
	bellTx := &mockDoorbellEnd{pair: pair, isEndB: false}
	bellRx := &mockDoorbellEnd{pair: pair, isEndB: true}

	var producer, consumer Channel[sampleMsg, *mockDoorbellEnd]
	if err := producer.InitProducer(&shared.Header, shared.Slots[:], bellTx); err != nil {
		t.Fatalf("InitProducer: %v", err)
	}
	if err := consumer.AttachConsumer(&shared.Header, shared.Slots[:], bellRx); err != nil {
		t.Fatalf("AttachConsumer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const total = 2000
	errCh := make(chan error, 1)
	go func() {
		for i := uint32(0); i < total; i++ {
			if err := producer.Send(ctx, sampleMsg{Seq: i, Core: 0, Payload: uint64(i) ^ 0xCAFEBABE}); err != nil {
				errCh <- err
				return
			}
		}
		producer.Close()
		errCh <- nil
	}()

	for i := uint32(0); i < total; i++ {
		msg, err := consumer.Recv(ctx)
		if err != nil {
			t.Fatalf("Recv(%d): %v", i, err)
		}
		if msg.Seq != i || msg.Payload != (uint64(i)^0xCAFEBABE) {
			t.Fatalf("Recv(%d) mismatch: %+v", i, msg)
		}
	}

	if _, err := consumer.Recv(ctx); err != ErrClosed {
		t.Fatalf("expected ErrClosed after drain, got %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("producer error: %v", err)
	}
}

// A zero-value doorbell (NoDoorbell{} or a nil pointer) means "no doorbell":
// the channel must not call it, and Send/Recv fall back to yielding.
func TestChannelWithoutDoorbell(t *testing.T) {
	t.Run("NoDoorbell", func(t *testing.T) {
		var shared SharedRing16[sampleMsg]
		var tx, rx Channel[sampleMsg, NoDoorbell]
		runNoBell(t, &shared, &tx, &rx, NoDoorbell{}, NoDoorbell{})
	})
	t.Run("nil pointer", func(t *testing.T) {
		var shared SharedRing16[sampleMsg]
		var tx, rx Channel[sampleMsg, *mockDoorbellEnd]
		// A call through the nil pointer would panic in mockDoorbellEnd.
		runNoBell(t, &shared, &tx, &rx, nil, nil)
	})
}

func runNoBell[B Doorbell](t *testing.T, shared *SharedRing16[sampleMsg], tx, rx *Channel[sampleMsg, B], txBell, rxBell B) {
	t.Helper()
	if err := tx.InitProducer(&shared.Header, shared.Slots[:], txBell); err != nil {
		t.Fatalf("InitProducer: %v", err)
	}
	if err := rx.AttachConsumer(&shared.Header, shared.Slots[:], rxBell); err != nil {
		t.Fatalf("AttachConsumer: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const total = 100 // more than the ring holds, so Send has to wait
	go func() {
		for i := uint32(0); i < total; i++ {
			_ = tx.Send(ctx, sampleMsg{Seq: i})
		}
	}()
	for i := uint32(0); i < total; i++ {
		msg, err := rx.Recv(ctx)
		if err != nil {
			t.Fatalf("Recv(%d): %v", i, err)
		}
		if msg.Seq != i {
			t.Fatalf("Recv(%d) got seq %d", i, msg.Seq)
		}
	}
}
