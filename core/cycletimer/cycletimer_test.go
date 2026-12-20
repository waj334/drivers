package cycletimer

import (
	"testing"
	"time"
)

// fakeCounter returns the values in next, in order.
type fakeCounter struct {
	next *[]uint32
}

func (fakeCounter) Start() error { return nil }

func (f fakeCounter) Cycles() uint32 {
	v := (*f.next)[0]
	*f.next = (*f.next)[1:]
	return v
}

func TestSinceWraps(t *testing.T) {
	values := []uint32{0xFFFF_FF00, 0x0000_0100}
	timer := New(fakeCounter{&values}, 480_000_000)
	start := timer.Now()
	if got := timer.Since(start); got != 0x200 {
		t.Fatalf("Since across the wrap = %#x, want 0x200", got)
	}
}

func TestConversions(t *testing.T) {
	timer := New(fakeCounter{}, 480_000_000)
	if got := timer.Micros(480_000); got != 1000 {
		t.Errorf("Micros(480000) = %d, want 1000", got)
	}
	if got := timer.Duration(4_800_000_000 / 2); got != 5*time.Second {
		t.Errorf("Duration = %v, want 5s", got)
	}
	// The largest count must not overflow the conversion.
	if got := timer.Micros(0xFFFF_FFFF); got != 8_947_848 {
		t.Errorf("Micros(max) = %d, want 8947848", got)
	}
}

func TestStats(t *testing.T) {
	var s Stats
	if s.Mean() != 0 || s.Count() != 0 {
		t.Fatal("zero Stats not empty")
	}
	for _, c := range []uint32{30, 10, 20, 0xFFFF_FFFF} {
		s.Add(c)
	}
	if s.Count() != 4 || s.Min() != 10 || s.Max() != 0xFFFF_FFFF {
		t.Fatalf("count/min/max = %d/%d/%d", s.Count(), s.Min(), s.Max())
	}
	if want := uint32((60 + uint64(0xFFFF_FFFF)) / 4); s.Mean() != want {
		t.Fatalf("Mean = %d, want %d (no overflow)", s.Mean(), want)
	}
	s.Reset()
	if s.Count() != 0 {
		t.Fatal("Reset left measurements")
	}
}
