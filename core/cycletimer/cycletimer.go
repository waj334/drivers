// Package cycletimer times code with a CPU cycle counter: any
// cycles.Counter, such as the Cortex-M DWT (cortexm.DWT) or the Xtensa
// CCOUNT (lx.CCOUNT). It converts cycles to time with the core clock
// frequency the caller gives, and keeps min/mean/max statistics. Nothing
// allocates, so it can time hot loops.
package cycletimer

import (
	"time"

	"pkg.si-go.dev/chip/core/hal/cycles"
)

// Timer reads a cycle counter that counts at Hz.
type Timer[C cycles.Counter] struct {
	counter C
	hz      uint64
}

// New returns a Timer for counter, which counts at hz (the core clock).
func New[C cycles.Counter](counter C, hz uint64) Timer[C] {
	return Timer[C]{counter: counter, hz: hz}
}

// Start starts the counter (see cycles.Counter.Start). Calling it before a
// measurement keeps the count running if a debug probe stopped it.
func (t Timer[C]) Start() error {
	return t.counter.Start()
}

// Now returns the cycle count, to pass to Since later.
func (t Timer[C]) Now() uint32 {
	return t.counter.Cycles()
}

// Since returns the cycles elapsed since start, a value Now returned. It is
// exact for intervals shorter than 2^32 cycles.
func (t Timer[C]) Since(start uint32) uint32 {
	return t.counter.Cycles() - start
}

// Hz returns the counter's frequency.
func (t Timer[C]) Hz() uint64 {
	return t.hz
}

// Duration converts cycles to a duration.
func (t Timer[C]) Duration(cycles uint32) time.Duration {
	return time.Duration(uint64(cycles) * uint64(time.Second) / t.hz)
}

// Micros converts cycles to whole microseconds.
func (t Timer[C]) Micros(cycles uint32) uint32 {
	return uint32(uint64(cycles) * 1_000_000 / t.hz)
}

// Stats accumulates the minimum, mean and maximum of cycle counts. The zero
// value is empty.
type Stats struct {
	n        uint32
	min, max uint32
	sum      uint64
}

// Add records one measurement.
func (s *Stats) Add(cycles uint32) {
	if s.n == 0 || cycles < s.min {
		s.min = cycles
	}
	if cycles > s.max {
		s.max = cycles
	}
	s.sum += uint64(cycles)
	s.n++
}

// Reset empties s.
func (s *Stats) Reset() {
	*s = Stats{}
}

// Count returns the number of measurements.
func (s *Stats) Count() uint32 {
	return s.n
}

// Min returns the smallest measurement, or 0 if there are none.
func (s *Stats) Min() uint32 {
	return s.min
}

// Max returns the largest measurement, or 0 if there are none.
func (s *Stats) Max() uint32 {
	return s.max
}

// Mean returns the mean measurement, or 0 if there are none.
func (s *Stats) Mean() uint32 {
	if s.n == 0 {
		return 0
	}
	return uint32(s.sum / uint64(s.n))
}
