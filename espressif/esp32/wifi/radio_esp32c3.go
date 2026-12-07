//go:build esp32c3

package wifi

import (
	"unsafe"

	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3"
	"pkg.si-go.dev/chip/riscv/rv32"
	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

var (
	wifiISRFunc unsafe.Pointer
	wifiISRArg  unsafe.Pointer
)

// FactoryMAC returns the factory IEEE 802.11 station MAC address burned into
// ESP32-C3 eFuse BLOCK1.
func FactoryMAC() [6]byte {
	return radio.FactoryMAC()
}

func enableWifiISR() {
	esp32c3.IrqWifiMac.Enable()
	esp32c3.IrqWifiPwr.Enable()
}

func disableWifiISR() {
	esp32c3.IrqWifiMac.Disable()
	esp32c3.IrqWifiPwr.Disable()
}

// WifiMacHandler services ESP32-C3 interrupt source 0 (WIFI_MAC).
//
//sigo:export WifiMacHandler
//sigo:section .iram1
func WifiMacHandler() {
	fn := wifiISRFunc
	if fn != nil {
		radio.CallISR(fn, wifiISRArg)
	}
}

// WifiPwrHandler services ESP32-C3 interrupt source 2 (WIFI_PWR).
//
//sigo:export WifiPwrHandler
//sigo:section .iram1
func WifiPwrHandler() {
	fn := wifiISRFunc
	if fn != nil {
		radio.CallISR(fn, wifiISRArg)
	}
}

//sigo:export sigoWifiSetIntr _sigo_wifi_set_intr
func sigoWifiSetIntr(cpuNo int32, intrSource, intrNum uint32, intrPrio int32) {}

//sigo:export sigoWifiClearIntr _sigo_wifi_clear_intr
func sigoWifiClearIntr(intrSource, intrNum uint32) {}

//sigo:export sigoWifiSetISR _sigo_wifi_set_isr
func sigoWifiSetISR(n int32, fn, arg unsafe.Pointer) {
	state := rv32.DisableInterrupts()
	wifiISRFunc = fn
	wifiISRArg = arg
	rv32.EnableInterrupts(state)
	enableWifiISR()
}

//sigo:export sigoWifiIntsOn _sigo_wifi_ints_on
//sigo:section .iram1
func sigoWifiIntsOn(mask uint32) {
	if mask != 0 {
		enableWifiISR()
	}
}

//sigo:export sigoWifiIntsOff _sigo_wifi_ints_off
//sigo:section .iram1
func sigoWifiIntsOff(mask uint32) {
	if mask != 0 {
		disableWifiISR()
	}
}
