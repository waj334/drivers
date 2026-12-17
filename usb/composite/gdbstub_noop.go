//go:build !(gdbstub && arm && cortexm && thumb2)

package composite

import "pkg.si-go.dev/chip/core/hal/usb"

func prepareDebugControllerStart() {}

func bindDebugDevice[ControllerT usb.DeviceController](_ *Device[ControllerT]) {}

func afterDebugControllerStart() {}
