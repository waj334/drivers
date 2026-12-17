//go:build gdbstub && !gdbstub_cdc && arm && cortexm && thumb2

package composite

import (
	"pkg.si-go.dev/chip/arm/cortexm/gdbstub"
	"pkg.si-go.dev/chip/core/hal/usb"
)

// gdbVendorFunction exposes a 1-interface, 1-endpoint Vendor Bulk WinUSB
// function ("SiGo GDB", class 0xFF / subclass 0x53 / protocol 0x47) marked as
// a debug function so it stays live while application USB functions are frozen.
type gdbVendorFunction struct {
	iface  uint8
	dataEP uint8
	strIdx uint8
	bound  bool
}

var autoGDBFunction gdbVendorFunction

func (f *gdbVendorFunction) Bind(a *Allocator) error {
	iface, err := a.AllocInterfaces(1)
	if err != nil {
		return err
	}
	ep, err := a.AllocEndpoint(true, true)
	if err != nil {
		return err
	}
	strIdx, err := a.AllocString(gdbstub.USBInterfaceName)
	if err != nil {
		return err
	}
	if err := a.SetWinUSB(iface, gdbstub.USBWinUSBGUID); err != nil {
		return err
	}
	a.MarkDebug()

	f.iface = iface
	f.dataEP = ep
	f.strIdx = strIdx
	f.bound = true
	return nil
}

func (f *gdbVendorFunction) AppendDescriptors(w *DescWriter, highSpeed bool) {
	maxPkt := uint16(64)
	if highSpeed {
		maxPkt = 512
	}
	// Interface Descriptor (9 bytes)
	w.Put9(
		9, descInterface,
		f.iface,
		0, // bAlternateSetting
		2, // Bulk OUT + Bulk IN
		gdbstub.USBInterfaceClass,
		gdbstub.USBInterfaceSubClass,
		gdbstub.USBInterfaceProtocol,
		f.strIdx,
	)
	// Bulk OUT Endpoint (7 bytes)
	w.Put7(
		7, descEndpoint,
		f.dataEP,
		0x02, // bmAttributes: Bulk
		byte(maxPkt), byte(maxPkt>>8),
		0,
	)
	// Bulk IN Endpoint (7 bytes)
	w.Put7(
		7, descEndpoint,
		0x80|f.dataEP,
		0x02, // bmAttributes: Bulk
		byte(maxPkt), byte(maxPkt>>8),
		0,
	)
}

func (f *gdbVendorFunction) OnReset() {
	gdbstub.OnBusReset()
}

func (f *gdbVendorFunction) OnConfigured(bus Bus, highSpeed bool) {
	maxPkt := uint16(64)
	if highSpeed {
		maxPkt = 512
	}
	bus.ConfigureEndpoint(f.dataEP, usb.EndpointBulk, true, true, maxPkt)
	bus.ArmOut(f.dataEP)
	gdbstub.SetTransportConfigured(true, maxPkt)
}

func (f *gdbVendorFunction) OnSetup(_ Bus, _ usb.SetupPacket) bool {
	return false
}

func (f *gdbVendorFunction) OnEP0Data(_ Bus, _ []byte) {}

func (f *gdbVendorFunction) OnTransfer(bus Bus, ep uint8, dirIn bool, data []byte) {
	if ep != f.dataEP {
		return
	}
	if dirIn {
		gdbstub.OnTxComplete()
		return
	}
	if len(data) > 0 {
		gdbstub.OnRxPacket(data)
	}
	bus.ArmOut(f.dataEP)
}

func (f *gdbVendorFunction) OnSOF(_ Bus) {}
