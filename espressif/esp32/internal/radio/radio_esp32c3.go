//go:build esp32c3

// Package radio provides the shared ESP32-C3 2.4 GHz modem power domain, RF
// PHY calibration, Wi-Fi/BLE software coexistence, MAC readout, and OS
// adaptation layer used by both esp32/wifi and esp32/bluetooth.
package radio

import (
	"sync"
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

// Interface MAC type selectors matching ESP-IDF esp_mac_type_t.
const (
	MACStation   uint32 = 0
	MACSoftAP    uint32 = 1
	MACBluetooth uint32 = 2
)

var (
	modemMu       sync.Mutex
	modemRefCount int32
	phyClkCount   atomic.Int32

	macMu            sync.Mutex
	customBaseMACSet bool
	customBaseMAC    [6]byte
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

// SetBaseMAC overrides the base MAC address used to derive Station, SoftAP,
// and Bluetooth addresses. Passing an all-zero MAC restores FactoryMAC().
func SetBaseMAC(mac [6]byte) {
	macMu.Lock()
	defer macMu.Unlock()
	if mac == ([6]byte{}) {
		customBaseMACSet = false
		customBaseMAC = [6]byte{}
		return
	}
	customBaseMAC = mac
	customBaseMACSet = true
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

// InterfaceMAC returns the 6-byte hardware MAC address for ifType
// (0 = Wi-Fi Station, 1 = Wi-Fi SoftAP, 2 = Bluetooth).
func InterfaceMAC(ifType uint32) ([6]byte, bool) {
	macMu.Lock()
	custom := customBaseMACSet
	base := customBaseMAC
	macMu.Unlock()

	var mac [6]byte
	if custom {
		mac = base
	} else {
		mac = FactoryMAC()
	}
	switch ifType {
	case MACStation:
		return mac, true
	case MACSoftAP:
		deriveLocalMAC(&mac)
		return mac, true
	case MACBluetooth:
		// ESP32-C3 reserves 4 universal MAC addresses starting at FactoryMAC;
		// Bluetooth uses base + 2 (preserving the 24-bit IEEE OUI).
		nic := (uint32(mac[3])<<16 | uint32(mac[4])<<8 | uint32(mac[5])) + 2
		mac[3] = byte(nic >> 16)
		mac[4] = byte(nic >> 8)
		mac[5] = byte(nic)
		return mac, true
	default:
		return [6]byte{}, false
	}
}

// PhyEnable enables and (on first use) calibrates the shared 2.4 GHz RF PHY.
func PhyEnable() {
	cRadioPhyEnable()
}

// PhyDisable releases one reference to the shared 2.4 GHz RF PHY.
func PhyDisable() {
	cRadioPhyDisable()
}

// CoexInit initializes the shared Wi-Fi/BLE coexistence adapter and state.
func CoexInit() int32 {
	return cRadioCoexInit()
}

// CoexEnable enables Wi-Fi/BLE software coexistence arbitration.
func CoexEnable() int32 {
	return cRadioCoexEnable()
}

// SetDebug enables or disables UART diagnostic output from PHY/Coex/radio C
// libraries.
func SetDebug(enabled bool) {
	if enabled {
		cRadioSetDebug(1)
	} else {
		cRadioSetDebug(0)
	}
}

// CallISR invokes a C interrupt service callback fn(arg) from IRAM.
//
//sigo:section .iram1
func CallISR(fn, arg unsafe.Pointer) {
	cRadioCallISR(fn, arg)
}

// PHY critical section and hardware callbacks exported to C.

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

//sigo:export sigoInterruptsDisabled _sigo_interrupts_disabled
//sigo:section .iram1
func sigoInterruptsDisabled() bool {
	return rv32.InterruptState() != 0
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
