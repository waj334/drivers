//go:build esp32c3

package wifi

import (
	"sync/atomic"
	"unsafe"
	"volatile"

	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3"
	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3/hal/rng"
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

var (
	modemRefCount atomic.Int32
	phyClkCount   atomic.Int32

	wifiISRFunc unsafe.Pointer
	wifiISRArg  unsafe.Pointer

	customBaseMACSet bool
	customBaseMAC    [6]byte
)

// acquireModemDomain ungates the radio clocks and powers up the ESP32-C3 Wi-Fi/BT
// modem power domain on first reference, pulsing the shared modem reset.
func acquireModemDomain() {
	if modemRefCount.Add(1) != 1 {
		return
	}

	state := rv32.DisableInterrupts()

	// 1. Clear isolation & force-power-down on Wi-Fi and BT digital domains,
	//    then ungate the radio clock tree.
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
	rv32.EnableInterrupts(state)
}

// releaseModemDomain isolates and powers down the modem power domain when the
// last reference is dropped.
func releaseModemDomain() {
	if modemRefCount.Add(-1) != 0 {
		return
	}

	disableWifiISR()

	state := rv32.DisableInterrupts()
	rtc_cntl.RtcCntl.Digiso.SetWififorceiso(true)
	rtc_cntl.RtcCntl.Digpwc.SetWififorcepd(true)
	rtc_cntl.RtcCntl.Digiso.SetBtforceiso(true)
	rtc_cntl.RtcCntl.Digpwc.SetBtforcepd(true)
	rv32.EnableInterrupts(state)

	cPhyInitFlagReset()
}

func enablePhyClock() {
	if phyClkCount.Add(1) == 1 {
		state := rv32.DisableInterrupts()
		apb_ctrl.ApbCtrl.Wificlken.StoreBits(systemWifiClkWifiBtCommonM)
		rv32.EnableInterrupts(state)
	}
}

func disablePhyClock() {
	phyClkCount.Add(-1)
	// Mirror ESP-IDF: keep WIFI_CLK_EN ungated while the modem domain is active
	// so MAC/BB register accesses during stop/reconfigure never stall the bus.
}

func resetWifiMAC() {
	state := rv32.DisableInterrupts()
	apb_ctrl.ApbCtrl.Wifirsten.StoreBits(wifiMacRst)
	apb_ctrl.ApbCtrl.Wifirsten.ClearBits(wifiMacRst)
	rv32.EnableInterrupts(state)
}

func slowclkCalGet() uint32 {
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

func deriveLocalMAC(mac *[6]byte) {
	base := mac[0]
	for i := 0; i < 64; i++ {
		derived := (base | 0x02) ^ byte(i<<2)
		if derived != base {
			mac[0] = derived
			return
		}
	}
}

func interfaceMAC(ifType uint32) ([6]byte, bool) {
	var mac [6]byte
	if customBaseMACSet {
		mac = customBaseMAC
	} else {
		mac = FactoryMAC()
	}
	switch ifType {
	case 0: // Station
		return mac, true
	case 1: // SoftAP
		deriveLocalMAC(&mac)
		return mac, true
	case 2: // Bluetooth
		deriveLocalMAC(&mac)
		mac[5]++
		return mac, true
	default:
		return [6]byte{}, false
	}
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
		cCallISR(fn, wifiISRArg)
	}
}

// WifiPwrHandler services ESP32-C3 interrupt source 2 (WIFI_PWR).
//
//sigo:export WifiPwrHandler
//sigo:section .iram1
func WifiPwrHandler() {
	fn := wifiISRFunc
	if fn != nil {
		cCallISR(fn, wifiISRArg)
	}
}

// PHY critical section and register callbacks exported to C.

//sigo:export sigoPhyEnterCritical _sigo_phy_enter_critical
//sigo:section .iram1
func sigoPhyEnterCritical() uint32 {
	return rv32.DisableInterrupts()
}

//sigo:export sigoPhyExitCritical _sigo_phy_exit_critical
//sigo:section .iram1
func sigoPhyExitCritical(level uint32) {
	rv32.EnableInterrupts(level)
}

//sigo:export sigoPhyDportRegRead _sigo_phy_dport_reg_read
//sigo:section .iram1
func sigoPhyDportRegRead(reg uint32) uint32 {
	return volatile.LoadUint32((*uint32)(unsafe.Pointer(uintptr(reg))))
}

//sigo:export sigoPhyRtcGetXtal _sigo_phy_rtc_get_xtal
//sigo:section .iram1
func sigoPhyRtcGetXtal() uint32 {
	return esp32c3.XTALFrequency / 1_000_000
}

//sigo:export sigoFillRandom _sigo_fill_random
func sigoFillRandom(dst unsafe.Pointer, n uint32) {
	if dst == nil || n == 0 {
		return
	}
	buf := unsafe.Slice((*byte)(dst), int(n))
	_, _ = rng.RNG.Read(buf)
}

//sigo:export sigoRandomU32 _sigo_random_u32
func sigoRandomU32() uint32 {
	return rng.RNG.Uint32()
}

//sigo:export sigoTimerGetTimeUs _sigo_timer_get_time_us
func sigoTimerGetTimeUs() int64 {
	return int64(esp32c3.Micros())
}
