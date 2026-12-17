//go:build gdbstub && arm && cortexm && thumb2

package composite

import (
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm/gdbstub"
	"pkg.si-go.dev/chip/core/hal/usb"
)

func init() {
	_ = RegisterAutoFunction(&autoGDBFunction)
}

func prepareDebugControllerStart() {
	// If standalone USB fallback started before a late composite.Device.Start(),
	// detach standalone cleanly so this composite Device owns the controller.
	gdbstub.StopStandaloneForComposite()
}

func bindDebugDevice[ControllerT usb.DeviceController](d *Device[ControllerT]) {
	if !autoGDBFunction.bound {
		return
	}
	// Default to 64 bytes prior to bus reset; OnConfigured updates the live
	// negotiated Full-Speed (64) or High-Speed (512) packet size.
	gdbstub.BindCompositeTransport(
		unsafe.Pointer(d),
		autoGDBFunction.dataEP,
		64,
		debugDeviceSendThunk[ControllerT],
		debugDeviceFreezeThunk[ControllerT],
	)
}

func afterDebugControllerStart() {
	gdbstub.ElevateUSBPriorities()
}

func debugDeviceSendThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, ep uint8, data []byte, zlpIfExact bool) {
	(*Device[ControllerT])(ctx).Send(ep, data, zlpIfExact)
}

func debugDeviceFreezeThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, frozen bool) {
	(*Device[ControllerT])(ctx).SetDebugFrozen(frozen)
}
