//go:build esp32c3

package radio

import (
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3"
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3/hal/rng"
	"pkg.si-go.dev/chip/riscv/rv32"
)

const xtalFrequency = esp32c3.XTALFrequency

// osLock enters a critical section of the OS adapter and returns the previous
// interrupt state for osUnlock. The ESP32-C3 has one core, so masking
// interrupts is enough.
//
//sigo:section .iram1
func osLock() uint32 {
	return rv32.DisableInterrupts()
}

// osUnlock leaves the critical section osLock entered.
//
//sigo:section .iram1
func osUnlock(state uint32) {
	rv32.EnableInterrupts(state)
}

//sigo:section .iram1
func inInterrupt() bool {
	return rv32.InInterrupt()
}

//sigo:section .iram1
func interruptState() uint32 {
	return rv32.InterruptState()
}

func micros() uint64 {
	return esp32c3.Micros()
}

func delayMicros(us uint32) {
	esp32c3.DelayMicros(us)
}

func fillRandom(buf []byte) {
	_, _ = rng.RNG.Read(buf)
}

func randomUint32() uint32 {
	return rng.RNG.Uint32()
}
