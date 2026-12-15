//go:build esp32c3

package radio

import (
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3"
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3/reg/apb_ctrl"
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3/reg/efuse"
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3/reg/rtc_cntl"
	"pkg.si-go.dev/chip/riscv/rv32"
)

const (
	// APB_CTRL.WIFI_CLK_EN bitmasks (from ESP-IDF system_reg.h / esp-radio).
	systemWifiClkEn            uint32 = 0x00FB_9FCF
	systemWifiClkI2CClkEn      uint32 = 1 << 5
	systemWifiClkWifiBtCommonM uint32 = 0x0078_078F

	// APB_CTRL.WIFI_RST_EN bitmasks (from ESP-IDF syscon_reg.h / esp-radio).
	wifiBBRst     uint32 = 1 << 0
	feRst         uint32 = 1 << 1
	wifiMacRst    uint32 = 1 << 2
	btBBRst       uint32 = 1 << 3
	btMacRst      uint32 = 1 << 4
	rwBtMacRst    uint32 = 1 << 9
	rwBtMacRegRst uint32 = 1 << 11
	btBBRegRst    uint32 = 1 << 13

	modemResetWhenPowerUp = wifiBBRst | feRst | wifiMacRst |
		btBBRst | btMacRst | rwBtMacRst | rwBtMacRegRst | btBBRegRst

	// RTC slow clock calibration format conversion (STORE1 Q13.19 -> Wi-Fi Q20.12).
	rtcClkCalFract        = 19
	wifiLightSleepClkBits = 12
	defaultSlowclkCal     = (1_000_000 << wifiLightSleepClkBits) / 136_000
)

// AcquireModem ungates the radio clocks and powers up the ESP32-C3 Wi-Fi/BT
// modem power domain on first reference, pulsing the shared modem reset.
func AcquireModem() {
	modemMu.Lock()
	defer modemMu.Unlock()

	modemRefCount++
	if modemRefCount != 1 {
		return
	}

	state := rv32.DisableInterrupts()

	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(false)
	rtc_cntl.RtcCntl.Digiso.SetBtforceiso(false)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(false)
	rtc_cntl.RtcCntl.Digpwc.SetBtforcepd(false)

	clk := (apb_ctrl.ApbCtrl.Wificlken.Load() | systemWifiClkEn) &^ systemWifiClkI2CClkEn
	apb_ctrl.ApbCtrl.Wificlken.Store(clk)

	rv32.EnableInterrupts(state)

	// Give the power domain 10 us to settle before pulsing modem reset
	// (mirrors ESP-IDF esp_wifi_bt_power_domain_on).
	esp32c3.ROMDelayMicros(10)

	state = rv32.DisableInterrupts()
	apb_ctrl.ApbCtrl.Wifirsten.StoreBits(modemResetWhenPowerUp)
	apb_ctrl.ApbCtrl.Wifirsten.ClearBits(modemResetWhenPowerUp)
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(false)
	rtc_cntl.RtcCntl.Digiso.SetBtforceiso(false)
	rv32.EnableInterrupts(state)
}

// ReleaseModem isolates and powers down the shared modem power domain when the
// last radio user (Wi-Fi and/or BLE) releases its reference.
func ReleaseModem() {
	modemMu.Lock()
	defer modemMu.Unlock()

	if modemRefCount <= 0 {
		return
	}
	modemRefCount--
	if modemRefCount != 0 {
		return
	}

	cCoexResetOnPowerDown()

	state := rv32.DisableInterrupts()
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(true)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(true)
	rtc_cntl.RtcCntl.Digiso.SetBtforceiso(true)
	rtc_cntl.RtcCntl.Digpwc.SetBtforcepd(true)
	rv32.EnableInterrupts(state)

	cPhyInitFlagReset()
}

// EnablePhyClock ungates the shared Wi-Fi/BT PHY clock bits.
func EnablePhyClock() {
	if phyClkCount.Add(1) == 1 {
		state := rv32.DisableInterrupts()
		apb_ctrl.ApbCtrl.Wificlken.StoreBits(systemWifiClkWifiBtCommonM)
		rv32.EnableInterrupts(state)
	}
}

// DisablePhyClock decrements the PHY clock reference count while keeping
// WIFI_CLK_EN ungated while the modem domain is active.
func DisablePhyClock() {
	phyClkCount.Add(-1)
}

// EnableWifiClock is a no-op on ESP32-C3; AcquireModem enables WIFI_CLK_EN.
func EnableWifiClock() {}

// DisableWifiClock is a no-op on ESP32-C3.
func DisableWifiClock() {}

// ChipRevisionMajor is unused on ESP32-C3.
func ChipRevisionMajor() uint8 { return 0 }

// ResetWifiMAC pulses the Wi-Fi MAC reset bit in APB_CTRL.WIFI_RST_EN.
func ResetWifiMAC() {
	state := rv32.DisableInterrupts()
	apb_ctrl.ApbCtrl.Wifirsten.StoreBits(wifiMacRst)
	apb_ctrl.ApbCtrl.Wifirsten.ClearBits(wifiMacRst)
	rv32.EnableInterrupts(state)
}

// SlowclkCalGet returns the calibrated RTC slow clock period in Q20.12 format.
func SlowclkCalGet() uint32 {
	period := rtc_cntl.RtcCntl.Store1.Load()
	if period == 0 {
		return defaultSlowclkCal
	}
	return period >> (rtcClkCalFract - wifiLightSleepClkBits)
}

// FactoryMAC returns the factory IEEE 802.11 station MAC address burned into
// ESP32-C3 eFuse BLOCK1.
func FactoryMAC() [6]byte {
	w0 := efuse.Efuse.Rdmacspisys0.Load()
	w1 := efuse.Efuse.Rdmacspisys1.Load()
	return [6]byte{
		byte(w1 >> 8),
		byte(w1),
		byte(w0 >> 24),
		byte(w0 >> 16),
		byte(w0 >> 8),
		byte(w0),
	}
}
