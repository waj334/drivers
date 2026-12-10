//go:build esp32s3

package radio

import (
	"sync/atomic"

	"pkg.si-go.dev/chip/xtensa/lx"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s3"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s3/hal/rng"
)

const xtalFrequency = esp32s3.XTALFrequency

// osLockOwner holds the core ID plus one of the core in the OS adapter's
// critical section; osLockDepth counts that core's nesting.
var (
	osLockOwner uint32
	osLockDepth [2]uint32
)

// osLock enters a critical section of the OS adapter and returns the previous
// interrupt state for osUnlock. Masking interrupts does not exclude the
// ESP32-S3's other core, so the section is also a spinlock the owning core
// may take again. The Wi-Fi and BLE libraries nest these sections.
//
//sigo:section .iram1
func osLock() uint32 {
	state := lx.DisableInterrupts()
	me := lx.CoreID() + 1
	if atomic.LoadUint32(&osLockOwner) == me {
		osLockDepth[me-1]++
		return state
	}
	for !atomic.CompareAndSwapUint32(&osLockOwner, 0, me) {
	}
	osLockDepth[me-1] = 1
	return state
}

// osUnlock leaves one level of the critical section osLock entered.
//
//sigo:section .iram1
func osUnlock(state uint32) {
	me := lx.CoreID()
	osLockDepth[me]--
	if osLockDepth[me] == 0 {
		atomic.StoreUint32(&osLockOwner, 0)
	}
	lx.EnableInterrupts(state)
}

//sigo:section .iram1
func inInterrupt() bool {
	return lx.InInterrupt()
}

//sigo:section .iram1
func interruptState() uint32 {
	return lx.InterruptState()
}

func micros() uint64 {
	return esp32s3.Micros()
}

func delayMicros(us uint32) {
	esp32s3.DelayMicros(us)
}

func fillRandom(buf []byte) {
	_, _ = rng.RNG.Read(buf)
}

func randomUint32() uint32 {
	return rng.RNG.Uint32()
}
