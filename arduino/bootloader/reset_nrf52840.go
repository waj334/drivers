//go:build nrf52840

package bootloader

import (
	"pkg.si-go.dev/chip/arm/cortexm"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/reg/power"
)

const (
	// nrfDFUMagicUF2Reset tells Adafruit_nRF52_Bootloader to enter UF2
	// mass-storage + Serial DFU mode across a soft reset.
	nrfDFUMagicUF2Reset = 0x57
)

func clearBootloaderMagic(_ uint32) {}

// ResetToBootloader writes DFU_MAGIC_UF2_RESET (0x57) into NRF_POWER.GPREGRET
// and triggers a Cortex-M system reset into the Adafruit UF2 bootloader.
func ResetToBootloader(_ uint32) {
	cortexm.DisableInterrupts()
	power.Power.Gpregret.Store(nrfDFUMagicUF2Reset)
	cortexm.SystemReset()
}
