//go:build esp32s2

package radio

import (
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2/reg/efuse"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2/reg/rtc_cntl"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2/reg/syscon"
	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s2/reg/system"
)

const (
	// SYSCON.WIFI_CLK_EN bitmasks for the ESP32-S2 (ESP-IDF syscon_reg.h /
	// esp-radio): 0x0038_07CF enables the shared modem + Wi-Fi clocks while
	// clearing unused BT/SDIO/EMAC bits.
	dportWifiClkWifiInit       uint32 = 0x0038_07CF
	dportWifiClkWifiEnM        uint32 = 0x0000_07CF
	dportWifiClkWifiBtCommonM  uint32 = 0x0000_03C9
	dportWifiClkClearUnusedM   uint32 = (1 << 4) | (1 << 5) | (1 << 11) | (1 << 12) | (1 << 13) | (1 << 14) | (3 << 16)

	// SYSCON.WIFI_RST_EN bitmasks.
	wifiBBRst  uint32 = 1 << 0
	feRst      uint32 = 1 << 1
	wifiMacRst uint32 = 1 << 2

	modemResetWhenPowerUp = wifiBBRst | feRst | wifiMacRst

	// RTC slow clock calibration format conversion (STORE1 Q13.19 -> Wi-Fi Q20.12).
	// The ESP32-S2 internal RC slow clock defaults to 90 kHz.
	rtcClkCalFract        = 19
	wifiLightSleepClkBits = 12
	defaultSlowclkCal     = (1_000_000 << wifiLightSleepClkBits) / 90_000
)

// AcquireModem ungates the radio clocks, configures the undivided RTC slow
// light-sleep clock, and powers up the ESP32-S2 Wi-Fi modem power domain on
// first reference.
func AcquireModem() {
	modemMu.Lock()
	defer modemMu.Unlock()

	modemRefCount++
	if modemRefCount != 1 {
		return
	}

	state := esp32s2.Lock()

	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(false)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(false)

	clk := (syscon.Syscon.Wificlken.Load() | dportWifiClkWifiInit) &^ dportWifiClkClearUnusedM
	syscon.Syscon.Wificlken.Store(clk)

	// Select the undivided RTC slow clock for Wi-Fi light-sleep timing; the
	// divider resets to 255 on ESP32-S2.
	system.System.Lpckdivint.SetLpckdivnum(0)
	frac := system.System.Btlpckdivfrac.Load()
	frac &^= system.RegisterBtlpckdivfracFieldLpclksel8mMask |
		system.RegisterBtlpckdivfracFieldLpclkselxtalMask |
		system.RegisterBtlpckdivfracFieldLpclkselxtal32kMask
	frac |= system.RegisterBtlpckdivfracFieldLpclkselrtcslowMask
	system.System.Btlpckdivfrac.Store(frac)

	esp32s2.Unlock(state)

	esp32s2.DelayMicros(10)

	state = esp32s2.Lock()
	syscon.Syscon.Wifirsten.StoreBits(modemResetWhenPowerUp)
	syscon.Syscon.Wifirsten.ClearBits(modemResetWhenPowerUp)
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(false)
	esp32s2.Unlock(state)
}

// ReleaseModem isolates and powers down the Wi-Fi modem power domain when the
// last reference is released.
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

	state := esp32s2.Lock()
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(true)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(true)
	esp32s2.Unlock(state)

	cPhyInitFlagReset()
}

// EnablePhyClock ungates the shared PHY clock bits in SYSCON.WIFI_CLK_EN.
func EnablePhyClock() {
	if phyClkCount.Add(1) == 1 {
		state := esp32s2.Lock()
		syscon.Syscon.Wificlken.StoreBits(dportWifiClkWifiBtCommonM)
		esp32s2.Unlock(state)
	}
}

// DisablePhyClock decrements the PHY clock reference count.
func DisablePhyClock() {
	phyClkCount.Add(-1)
}

// EnableWifiClock ungates the Wi-Fi module clock bits in SYSCON.WIFI_CLK_EN.
func EnableWifiClock() {
	state := esp32s2.Lock()
	syscon.Syscon.Wificlken.StoreBits(dportWifiClkWifiEnM)
	esp32s2.Unlock(state)
}

// DisableWifiClock leaves WIFI_CLK_EN ungated until ReleaseModem powers down
// the modem domain, matching EnablePhyClock/DisablePhyClock.
func DisableWifiClock() {}

// ResetWifiMAC pulses the Wi-Fi MAC reset bit in SYSCON.WIFI_RST_EN.
func ResetWifiMAC() {
	state := esp32s2.Lock()
	syscon.Syscon.Wifirsten.StoreBits(wifiMacRst)
	syscon.Syscon.Wifirsten.ClearBits(wifiMacRst)
	esp32s2.Unlock(state)
}

// SlowclkCalGet returns the calibrated RTC slow clock period in Q20.12 format.
func SlowclkCalGet() uint32 {
	period := rtc_cntl.RtcCntl.Store1.Load()
	if period == 0 {
		return defaultSlowclkCal
	}
	return period >> (rtcClkCalFract - wifiLightSleepClkBits)
}

// ChipRevisionMajor returns WAFER_VERSION_MAJOR from ESP32-S2 eFuse BLOCK1
// (word 3 bits 19:18) for phy_eco_version_sel.
func ChipRevisionMajor() uint8 {
	return uint8((efuse.Efuse.Rdmacspisys3.Load() >> 18) & 0x3)
}

// FactoryMAC returns the factory IEEE 802.11 station MAC address burned into
// ESP32-S2 eFuse BLOCK1.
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
