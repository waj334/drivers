//go:build gdbstub && gdbstub_cdc && arm && cortexm && thumb2

package composite

import (
	"pkg.si-go.dev/chip/arm/cortexm/gdbstub"
	"pkg.si-go.dev/chip/core/hal/usb"
)

const (
	gdbCDCSetLineCoding        uint8 = 0x20
	gdbCDCGetLineCoding        uint8 = 0x21
	gdbCDCSetControlLineState  uint8 = 0x22
)

// gdbCDCFunction exposes an optional 2-interface CDC-ACM virtual serial port
// ("SiGo GDB") when built with `-tags gdbstub,gdbstub_cdc` so standard GDB
// `target remote /dev/ttyACMx` / `COMx` can attach directly without sigoc.
type gdbCDCFunction struct {
	commIface  uint8
	dataIface  uint8
	notifEP    uint8
	dataEP     uint8
	strIdx     uint8
	bound      bool
	lineCoding [7]byte
}

var autoGDBFunction = gdbCDCFunction{
	lineCoding: [7]byte{0x00, 0xC2, 0x01, 0x00, 0x00, 0x00, 0x08}, // 115200 8N1
}

func (f *gdbCDCFunction) Bind(a *Allocator) error {
	iface, err := a.AllocInterfaces(2)
	if err != nil {
		return err
	}
	notifEP, err := a.AllocEndpoint(true, false)
	if err != nil {
		return err
	}
	dataEP, err := a.AllocEndpoint(true, true)
	if err != nil {
		return err
	}
	strIdx, err := a.AllocString(gdbstub.USBInterfaceName)
	if err != nil {
		return err
	}
	a.MarkDebug()

	f.commIface = iface
	f.dataIface = iface + 1
	f.notifEP = notifEP
	f.dataEP = dataEP
	f.strIdx = strIdx
	f.bound = true
	return nil
}

func (f *gdbCDCFunction) AppendDescriptors(w *DescWriter, highSpeed bool) {
	maxPkt := uint16(64)
	notifInterval := uint8(16)
	if highSpeed {
		maxPkt = 512
		notifInterval = 8
	}
	// IAD (8 bytes)
	w.Put8(8, descIAD, f.commIface, 2, 0x02, 0x02, 0x00, f.strIdx)
	// CDC Communication Interface (9 bytes)
	w.Put9(9, descInterface, f.commIface, 0, 1, 0x02, 0x02, 0x00, f.strIdx)
	// Header Functional Descriptor (5 bytes)
	w.Put5(5, 0x24, 0x00, 0x10, 0x01)
	// Call Management Functional Descriptor (5 bytes)
	w.Put5(5, 0x24, 0x01, 0x00, f.dataIface)
	// ACM Functional Descriptor (4 bytes)
	w.Put4(4, 0x24, 0x02, 0x02)
	// Union Functional Descriptor (5 bytes)
	w.Put5(5, 0x24, 0x06, f.commIface, f.dataIface)
	// Notification Interrupt IN Endpoint (7 bytes)
	w.Put7(7, descEndpoint, 0x80|f.notifEP, 0x03, 8, 0, notifInterval)
	// CDC Data Interface (9 bytes)
	w.Put9(9, descInterface, f.dataIface, 0, 2, 0x0A, 0x00, 0x00, f.strIdx)
	// Data Bulk OUT Endpoint (7 bytes)
	w.Put7(7, descEndpoint, f.dataEP, 0x02, byte(maxPkt), byte(maxPkt>>8), 0)
	// Data Bulk IN Endpoint (7 bytes)
	w.Put7(7, descEndpoint, 0x80|f.dataEP, 0x02, byte(maxPkt), byte(maxPkt>>8), 0)
}

func (f *gdbCDCFunction) OnReset() {
	gdbstub.OnBusReset()
}

func (f *gdbCDCFunction) OnConfigured(bus Bus, highSpeed bool) {
	maxPkt := uint16(64)
	if highSpeed {
		maxPkt = 512
	}
	bus.ConfigureEndpoint(f.notifEP, usb.EndpointInterrupt, true, false, 8)
	bus.ConfigureEndpoint(f.dataEP, usb.EndpointBulk, true, true, maxPkt)
	bus.ArmOut(f.dataEP)
	gdbstub.SetTransportConfigured(true, maxPkt)
}

func (f *gdbCDCFunction) OnSetup(bus Bus, setup usb.SetupPacket) bool {
	if (setup.RequestType&0x60) != 0x20 || uint8(setup.Index) != f.commIface {
		return false
	}
	switch setup.Request {
	case gdbCDCSetLineCoding:
		if setup.Length == 0 {
			bus.EP0Ack()
		} else {
			bus.EP0AcceptOut(f)
		}
		return true
	case gdbCDCGetLineCoding:
		bus.EP0Send(f.lineCoding[:], setup.Length)
		return true
	case gdbCDCSetControlLineState:
		bus.EP0Ack()
		return true
	default:
		return false
	}
}

func (f *gdbCDCFunction) OnEP0Data(bus Bus, data []byte) {
	if len(data) >= 7 {
		copy(f.lineCoding[:], data[:7])
	}
	bus.EP0Ack()
}

func (f *gdbCDCFunction) OnTransfer(bus Bus, ep uint8, dirIn bool, data []byte) {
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

func (f *gdbCDCFunction) OnSOF(_ Bus) {}
