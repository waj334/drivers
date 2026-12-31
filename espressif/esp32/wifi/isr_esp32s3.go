//go:build esp32s3

package wifi

import (
	"unsafe"

	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s3"
	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

var (
	wifiISRFunc unsafe.Pointer
	wifiISRArg  unsafe.Pointer
)

func enableWifiISR() {
	esp32s3.IrqWifiMac.Enable()
	esp32s3.IrqWifiPwr.Enable()
}

func disableWifiISR() {
	esp32s3.IrqWifiMac.Disable()
	esp32s3.IrqWifiPwr.Disable()
}

// WifiMacHandler services ESP32-S3 interrupt source 0 (WIFI_MAC).
//
//sigo:export WifiMacHandler
//sigo:section .iram1
func WifiMacHandler() {
	fn := wifiISRFunc
	if fn != nil {
		radio.CallISR(fn, wifiISRArg)
	}
}

// WifiPwrHandler services ESP32-S3 interrupt source 2 (WIFI_PWR).
//
//sigo:export WifiPwrHandler
//sigo:section .iram1
func WifiPwrHandler() {
	fn := wifiISRFunc
	if fn != nil {
		radio.CallISR(fn, wifiISRArg)
	}
}

func sigoWifiSetIntr(cpuNo int32, intrSource, intrNum uint32, intrPrio int32) {}

func sigoWifiClearIntr(intrSource, intrNum uint32) {}

func sigoWifiSetISR(n int32, fn, arg unsafe.Pointer) {
	state := radio.Lock()
	wifiISRFunc = fn
	wifiISRArg = arg
	radio.Unlock(state)
	enableWifiISR()
}

//sigo:section .iram1
func sigoWifiIntsOn(mask uint32) {
	if mask != 0 {
		enableWifiISR()
	}
}

//sigo:section .iram1
func sigoWifiIntsOff(mask uint32) {
	if mask != 0 {
		disableWifiISR()
	}
}
