//go:build cortexm && !(stm32h7x7 && cortexm7) && !rp2040 && !rp2350 && !nrf52840

package bootloader

import (
	"unsafe"
	"volatile"

	"pkg.si-go.dev/chip/arm/cortexm"
)

func clearBootloaderMagic(magic uint32) {
	addr := (*uint32)(unsafe.Pointer(cortexm.StackTop() - 4))
	if volatile.LoadUint32(addr) == magic {
		volatile.StoreUint32(addr, 0)
	}
}

// ResetToBootloader writes magic to the top-of-SRAM double-tap location
// (StackTop - 4) and triggers a Cortex-M system reset.
func ResetToBootloader(magic uint32) {
	cortexm.DisableInterrupts()
	addr := (*uint32)(unsafe.Pointer(cortexm.StackTop() - 4))
	volatile.StoreUint32(addr, magic)
	cortexm.SystemReset()
}
