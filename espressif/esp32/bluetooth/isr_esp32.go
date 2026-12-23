//go:build esp32

package bluetooth

import (
	"unsafe"

	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32"
	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

var (
	btISR5Func unsafe.Pointer
	btISR5Arg  unsafe.Pointer
	btISR7Func unsafe.Pointer
	btISR7Arg  unsafe.Pointer
	btISR8Func unsafe.Pointer
	btISR8Arg  unsafe.Pointer
)

func disableBTISRs() {
	esp32.IrqBtBb.Disable()
	esp32.IrqRwbt.Disable()
	esp32.IrqRwble.Disable()
	esp32.IrqFromCpuIntr2.Disable()
	esp32.SetSoftwareInterrupt7Handler(nil)
}

//sigo:section .iram1
func btSwIntr7Handler() {
	fn := btISR7Func
	if fn != nil {
		radio.CallISR(fn, btISR7Arg)
	}
}

// FromCpuIntr2Handler delivers cross-core BTDM software interrupt 7 raised
// from core 1 on core 0.
//
//sigo:export FromCpuIntr2Handler
//sigo:section .iram1
func FromCpuIntr2Handler() {
	esp32.AckFromCPUIntr2()
	btSwIntr7Handler()
}

// RwbtHandler services ESP32 interrupt source 6 (RWBT), which shares
// BTDM logical interrupt vector 5 with RWBLE.
//
//sigo:export RwbtHandler
//sigo:section .iram1
func RwbtHandler() {
	fn := btISR5Func
	if fn != nil {
		radio.CallISR(fn, btISR5Arg)
	}
}

// RwbleHandler services ESP32 interrupt source 7 (RWBLE), which shares
// BTDM logical interrupt vector 5 with RWBT.
//
//sigo:export RwbleHandler
//sigo:section .iram1
func RwbleHandler() {
	fn := btISR5Func
	if fn != nil {
		radio.CallISR(fn, btISR5Arg)
	}
}

// BtBbHandler services ESP32 interrupt source 4 (BT_BB), mapped to BTDM
// logical interrupt vector 8.
//
//sigo:export BtBbHandler
//sigo:section .iram1
func BtBbHandler() {
	fn := btISR8Func
	if fn != nil {
		radio.CallISR(fn, btISR8Arg)
	}
}

//sigo:export sigoBtSetISR _sigo_bt_set_isr
func sigoBtSetISR(intrNo int32, fn, arg unsafe.Pointer) {
	switch intrNo {
	case 5:
		state := radio.Lock()
		btISR5Func = fn
		btISR5Arg = arg
		radio.Unlock(state)
		if fn != nil {
			esp32.IrqRwbt.Enable()
			esp32.IrqRwble.Enable()
		} else {
			esp32.IrqRwbt.Disable()
			esp32.IrqRwble.Disable()
		}
	case 7:
		state := radio.Lock()
		btISR7Func = fn
		btISR7Arg = arg
		radio.Unlock(state)
		if fn != nil {
			esp32.SetSoftwareInterrupt7Handler(btSwIntr7Handler)
			esp32.IrqFromCpuIntr2.Enable()
		} else {
			esp32.IrqFromCpuIntr2.Disable()
			esp32.SetSoftwareInterrupt7Handler(nil)
		}
	case 8:
		state := radio.Lock()
		btISR8Func = fn
		btISR8Arg = arg
		radio.Unlock(state)
		if fn != nil {
			esp32.IrqBtBb.Enable()
		} else {
			esp32.IrqBtBb.Disable()
		}
	}
}

//sigo:export sigoBtCauseSwIntr _sigo_bt_cause_sw_intr
//sigo:section .iram1
func sigoBtCauseSwIntr(coreID, intrNo int32) int32 {
	if intrNo == 7 {
		esp32.TriggerSoftwareInterrupt7()
	}
	return 0
}
