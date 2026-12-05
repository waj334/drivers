//go:build rp2350

package bootloader

import (
	"pkg.si-go.dev/chip/arm/cortexm"
	"pkg.si-go.dev/chip/arm/cortexm/platform/raspberrypi/rp2350"
)

func clearBootloaderMagic(_ uint32) {}

// ResetToBootloader enters the RP2350 on-chip USB UF2 / PICOBOOT bootloader
// ("RP2350") via the bootrom reboot(BOOTSEL) function. If the bootrom refuses,
// it falls back to a plain system reset so the device never hangs.
func ResetToBootloader(_ uint32) {
	rp2350.ResetUSBBoot(0, 0)
	cortexm.SystemReset()
}
