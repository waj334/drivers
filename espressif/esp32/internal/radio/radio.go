//go:build esp32 || esp32c3 || esp32s2 || esp32s3

// Package radio provides the 2.4 GHz modem power domain, RF PHY calibration,
// Wi-Fi/BLE software coexistence, MAC readout, and OS adaptation layer that
// esp32/wifi and esp32/bluetooth share on the ESP32, ESP32-C3, ESP32-S2, and ESP32-S3.
package radio

import (
	"sync"
	"sync/atomic"
	"unsafe"
	"volatile"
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
		// The chip reserves 4 universal MAC addresses starting at FactoryMAC;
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

// Lock enters the critical section that guards the OS adapter's state and
// returns the state to pass to Unlock. It masks interrupts on the calling
// core and, on dual-core chips, excludes the other core. Sections nest; keep
// them short.
//
//sigo:section .iram1
func Lock() uint32 {
	return osLock()
}

// Unlock leaves the critical section Lock entered.
//
//sigo:section .iram1
func Unlock(state uint32) {
	osUnlock(state)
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
	return osLock()
}

//sigo:export sigoPhyExitCritical _sigo_phy_exit_critical
//sigo:section .iram1
func sigoPhyExitCritical(level uint32) {
	osUnlock(level)
}

//sigo:export sigoInterruptsDisabled _sigo_interrupts_disabled
//sigo:section .iram1
func sigoInterruptsDisabled() bool {
	return interruptState() != 0
}

//sigo:export sigoPhyDportRegRead _sigo_phy_dport_reg_read
//sigo:section .iram1
func sigoPhyDportRegRead(reg uint32) uint32 {
	return volatile.LoadUint32((*uint32)(unsafe.Pointer(uintptr(reg))))
}

//sigo:export sigoPhyRtcGetXtal _sigo_phy_rtc_get_xtal
//sigo:section .iram1
func sigoPhyRtcGetXtal() uint32 {
	return xtalFrequency / 1_000_000
}

//sigo:export sigoPhyChipRevMajor _sigo_phy_chip_rev_major
func sigoPhyChipRevMajor() uint8 {
	return ChipRevisionMajor()
}

// sigoRadioWrite prints the radio libraries' diagnostic output on the
// program's console.
//
//sigo:export sigoRadioWrite _sigo_radio_write
func sigoRadioWrite(buf *byte, n int32) {
	if buf == nil || n <= 0 {
		return
	}
	print(unsafe.String(buf, int(n)))
}

//sigo:export sigoFillRandom _sigo_fill_random
func sigoFillRandom(dst unsafe.Pointer, n uint32) {
	if dst == nil || n == 0 {
		return
	}
	buf := unsafe.Slice((*byte)(dst), int(n))
	fillRandom(buf)
}

//sigo:export sigoRandomU32 _sigo_random_u32
func sigoRandomU32() uint32 {
	return randomUint32()
}

//sigo:export sigoTimerGetTimeUs _sigo_timer_get_time_us
func sigoTimerGetTimeUs() int64 {
	return int64(micros())
}
