//go:build esp32s2

package radio

import (
	"pkg.si-go.dev/chip/xtensa/lx"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2/hal/rng"
)

const xtalFrequency = esp32s2.XTALFrequency

// osLock enters a critical section of the OS adapter and returns the previous
// interrupt state for osUnlock. The ESP32-S2 has one core, so masking
// interrupts is enough and nested calls preserve the outer level.
//
//sigo:section .iram1
func osLock() uint32 {
	return lx.DisableInterrupts()
}

// osUnlock leaves one level of the critical section osLock entered.
//
//sigo:section .iram1
func osUnlock(state uint32) {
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
	return esp32s2.Micros()
}

func delayMicros(us uint32) {
	esp32s2.DelayMicros(us)
}

func fillRandom(buf []byte) {
	_, _ = rng.RNG.Read(buf)
}

func randomUint32() uint32 {
	return rng.RNG.Uint32()
}
