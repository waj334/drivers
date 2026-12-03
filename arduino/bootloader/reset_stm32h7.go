//go:build stm32h7x7 && cortexm7

package bootloader

import (
	"pkg.si-go.dev/chip/arm/cortexm"
	"pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7x7/cm7/reg/pwr"
	"pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7x7/cm7/reg/rcc"
	"pkg.si-go.dev/chip/arm/cortexm/platform/st/stm32h7x7/cm7/reg/rtc"
)

func clearBootloaderMagic(_ uint32) {}

// ResetToBootloader writes magic (e.g. SAMBAMagic = 0x07738135) into STM32H7
// backup register RTC.RTCBKP0R (used by Arduino GIGA R1 / Portenta H7 DFU
// bootloaders) and triggers a Cortex-M system reset.
func ResetToBootloader(magic uint32) {
	cortexm.DisableInterrupts()
	rcc.Rcc.Apb4enr.SetRtcapben(true)
	_ = rcc.Rcc.Apb4enr.Load()
	pwr.Pwr.Cr1.SetDbp(true)
	for i := 0; i < 10_000 && !pwr.Pwr.Cr1.GetDbp(); i++ {
	}
	rtc.Rtc.Rtcbkp0r.Store(magic)
	cortexm.SystemReset()
}
