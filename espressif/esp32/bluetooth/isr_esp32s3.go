//go:build esp32s3

package bluetooth

import (
	"unsafe"

	"pkg.si-go.dev/chip/xtensa/platform/espressif/esp32s3"
	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

var (
	btISR5Func unsafe.Pointer
	btISR5Arg  unsafe.Pointer
	btISR8Func unsafe.Pointer
	btISR8Arg  unsafe.Pointer
)

func disableBTISRs() {
	esp32s3.IrqBtBb.Disable()
	esp32s3.IrqRwbt.Disable()
	esp32s3.IrqRwble.Disable()
}

// BtBbHandler services ESP32-S3 interrupt source 5 (BT_BB).
//
//sigo:export BtBbHandler
//sigo:section .iram1
func BtBbHandler() {
	fn := btISR5Func
	if fn != nil {
		radio.CallISR(fn, btISR5Arg)
	}
}

// RwbtHandler services ESP32-S3 interrupt source 7 (RWBT), which shares
// BTDM logical interrupt vector 5 with BT_BB.
//
//sigo:export RwbtHandler
//sigo:section .iram1
func RwbtHandler() {
	fn := btISR5Func
	if fn != nil {
		radio.CallISR(fn, btISR5Arg)
	}
}

// RwbleHandler services ESP32-S3 interrupt source 8 (RWBLE).
//
//sigo:export RwbleHandler
//sigo:section .iram1
func RwbleHandler() {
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
		esp32s3.IrqRwbt.Enable()
		esp32s3.IrqBtBb.Enable()
	case 8:
		state := radio.Lock()
		btISR8Func = fn
		btISR8Arg = arg
		radio.Unlock(state)
		esp32s3.IrqRwble.Enable()
	}
}
