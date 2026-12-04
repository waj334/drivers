//go:build rp2040

package bootloader

import "pkg.si-go.dev/chip/arm/cortexm/platform/raspberrypi/rp2040"

func clearBootloaderMagic(_ uint32) {}

// ResetToBootloader enters the RP2040 on-chip USB UF2 / PICOBOOT bootloader
// ("RPI-RP2") via Bootrom reset_usb_boot(0, 0).
func ResetToBootloader(_ uint32) {
	rp2040.ResetUSBBoot(0, 0)
}
