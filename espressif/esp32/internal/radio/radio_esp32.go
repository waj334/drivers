//go:build esp32

package radio

import (
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32/reg/apb_ctrl"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32/reg/dport"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32/reg/efuse"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32/reg/rtc_cntl"
)

const (
	// DPORT.WIFI_CLK_EN bitmasks (ESP32 TRM / esp-radio clocks_ll/esp32.rs).
	// Writing 0xFFFFFFFF keeps all modem/BT clock gates enabled; clearing
	// undocumented bits crashes the ESP32 BTDM controller.
	dportWifiClkEnAll         uint32 = 0xFFFF_FFFF
	dportWifiClkWifiBtCommonM uint32 = 0x0000_03C9

	// DPORT.CORE_RST_EN bitmasks for the ESP32 Wi-Fi/BT modem reset.
	wifiBBRst     uint32 = 1 << 0
	feRst         uint32 = 1 << 1
	wifiMacRst    uint32 = 1 << 2
	btBBRst       uint32 = 1 << 3
	btMacRst      uint32 = 1 << 4
	rwBtMacRst    uint32 = 1 << 9
	rwBtMacRegRst uint32 = 1 << 11

	modemResetWhenPowerUp = wifiBBRst | feRst | wifiMacRst |
		btBBRst | btMacRst | rwBtMacRst | rwBtMacRegRst

	// RTC slow clock calibration format conversion (STORE1 Q13.19 -> Wi-Fi Q20.12).
	rtcClkCalFract        = 19
	wifiLightSleepClkBits = 12
	defaultSlowclkCal     = (1_000_000 << wifiLightSleepClkBits) / 150_000
)

// AcquireModem ungates the radio clocks and powers up the ESP32 Wi-Fi/BT
// modem power domain on first reference, pulsing the shared modem reset.
func AcquireModem() {
	modemMu.Lock()
	defer modemMu.Unlock()

	modemRefCount++
	if modemRefCount != 1 {
		return
	}

	state := esp32.Lock()
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(false)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(false)
	dport.Dport.Wificlken.Store(dportWifiClkEnAll)
	esp32.Unlock(state)

	// Give the power domain 10 us to settle before pulsing modem reset
	// (mirrors ESP-IDF esp_wifi_bt_power_domain_on).
	esp32.DelayMicros(10)

	state = esp32.Lock()
	dport.Dport.Corersten.StoreBits(modemResetWhenPowerUp)
	dport.Dport.Corersten.ClearBits(modemResetWhenPowerUp)
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(false)
	esp32.Unlock(state)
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

	state := esp32.Lock()
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(true)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(true)
	esp32.Unlock(state)

	cPhyInitFlagReset()
}

// EnablePhyClock ungates the shared Wi-Fi/BT PHY clock bits.
func EnablePhyClock() {
	if phyClkCount.Add(1) == 1 {
		state := esp32.Lock()
		dport.Dport.Wificlken.StoreBits(dportWifiClkWifiBtCommonM)
		esp32.Unlock(state)
	}
}

// DisablePhyClock decrements the PHY clock reference count while keeping
// WIFI_CLK_EN ungated while the modem domain is active.
func DisablePhyClock() {
	phyClkCount.Add(-1)
}

// EnableWifiClock is a no-op on ESP32; AcquireModem enables WIFI_CLK_EN.
func EnableWifiClock() {}

// DisableWifiClock is a no-op on ESP32.
func DisableWifiClock() {}

// ChipRevisionMajor returns the ESP32 silicon ECO revision (0, 1, 2, or 3).
func ChipRevisionMajor() uint8 {
	ecoBit0 := (efuse.Efuse.Blk0rdata3.Load() >> 15) & 1
	ecoBit1 := (efuse.Efuse.Blk0rdata5.Load() >> 20) & 1
	ecoBit2 := (apb_ctrl.ApbCtrl.Date.Load() >> 31) & 1
	switch (ecoBit2 << 2) | (ecoBit1 << 1) | ecoBit0 {
	case 0:
		return 0
	case 1:
		return 1
	case 3:
		return 2
	case 7:
		return 3
	default:
		return 0
	}
}

// ResetWifiMAC pulses the Wi-Fi MAC reset bit in DPORT.CORE_RST_EN.
func ResetWifiMAC() {
	state := esp32.Lock()
	dport.Dport.Corersten.StoreBits(wifiMacRst)
	dport.Dport.Corersten.ClearBits(wifiMacRst)
	esp32.Unlock(state)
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
// ESP32 eFuse BLOCK0 (BLK0_RDATA1 / BLK0_RDATA2).
func FactoryMAC() [6]byte {
	w0 := efuse.Efuse.Blk0rdata1.Load()
	w1 := efuse.Efuse.Blk0rdata2.Load()
	return [6]byte{
		byte(w1 >> 8),
		byte(w1),
		byte(w0 >> 24),
		byte(w0 >> 16),
		byte(w0 >> 8),
		byte(w0),
	}
}
