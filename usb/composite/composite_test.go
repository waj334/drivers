package composite_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"pkg.si-go.dev/chip/core/hal/usb"
	"pkg.si-go.dev/drivers/usb/cdc"
	"pkg.si-go.dev/drivers/usb/composite"
)

type mockController struct {
	cb          usb.DeviceCallbacks
	started     bool
	stopped     bool
	addr        uint8
	sofEnabled  bool
	speed       usb.Speed
	stallCount  int
	zlpCount    int
	lastSendEP  uint8
	sentBuf     [512]byte
	sentLen     int
	epSizes     [16]uint16
	armOutCount [16]int
}

func (m *mockController) SetCallbacks(cb usb.DeviceCallbacks) { m.cb = cb }
func (m *mockController) Start() error                        { m.started = true; return nil }
func (m *mockController) Stop()                               { m.stopped = true }
func (m *mockController) SetAddress(addr uint8)               { m.addr = addr }
func (m *mockController) EnableSOF(enabled bool)              { m.sofEnabled = enabled }
func (m *mockController) ConfigureEndpoint(ep uint8, _ usb.EndpointType, _, _ bool, mps uint16) {
	m.epSizes[ep] = mps
}
func (m *mockController) ArmOut(ep uint8) {
	m.armOutCount[ep]++
}
func (m *mockController) Send(ep uint8, data []byte, _ bool) {
	m.lastSendEP = ep
	m.sentLen = copy(m.sentBuf[:], data)
}
func (m *mockController) SendZLP(uint8)    { m.zlpCount++ }
func (m *mockController) Stall(uint8)      { m.stallCount++ }
func (m *mockController) Speed() usb.Speed { return m.speed }
func (m *mockController) SerialNumber(dst []byte) int {
	return copy(dst, "SIGO123456789ABC")
}

func getDesc(m *mockController, descType, index uint8) []byte {
	m.sentLen = 0
	m.cb.OnSetup(m.cb.Context, usb.SetupPacket{
		RequestType: 0x80,
		Request:     0x06,
		Value:       uint16(descType)<<8 | uint16(index),
		Length:      0xFFFF,
	})
	return append([]byte(nil), m.sentBuf[:m.sentLen]...)
}

func configureDevice(m *mockController) {
	m.cb.OnBusReset(m.cb.Context)
	m.cb.OnSetup(m.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x09, Value: 1})
	m.cb.OnTransferComplete(m.cb.Context, 0, true, nil)
}

// mockVendorDebugFn simulates Phase 3's 1-endpoint-pair Vendor Bulk WinUSB GDB stub.
type mockVendorDebugFn struct {
	guid     string
	isDebug  bool
	iface    uint8
	ep       uint8
	strIdx   uint8
	rxBuf    [64]byte
	rxLen    int
	txReply  [64]byte
	sofTicks int
	resets   int
}

func (f *mockVendorDebugFn) Bind(a *composite.Allocator) error {
	iface, err := a.AllocInterfaces(1)
	if err != nil {
		return err
	}
	ep, err := a.AllocEndpoint(true, true)
	if err != nil {
		return err
	}
	strIdx, err := a.AllocString("SiGo GDB")
	if err != nil {
		return err
	}
	if err := a.SetWinUSB(iface, f.guid); err != nil {
		return err
	}
	if f.isDebug {
		a.MarkDebug()
	}
	f.iface = iface
	f.ep = ep
	f.strIdx = strIdx
	return nil
}

func (f *mockVendorDebugFn) AppendDescriptors(w *composite.DescWriter, highSpeed bool) {
	bulk := uint16(64)
	if highSpeed {
		bulk = 512
	}
	// Vendor interface: class 0xFF, subclass 0x53 ('S'), protocol 0x47 ('G')
	w.Put9(9, 0x04, f.iface, 0, 2, 0xFF, 0x53, 0x47, f.strIdx)
	w.Put7(7, 0x05, f.ep, 0x02, byte(bulk), byte(bulk>>8), 0)
	w.Put7(7, 0x05, 0x80|f.ep, 0x02, byte(bulk), byte(bulk>>8), 0)
}

func (f *mockVendorDebugFn) OnReset() { f.resets++ }

func (f *mockVendorDebugFn) OnConfigured(bus composite.Bus, highSpeed bool) {
	bulk := uint16(64)
	if highSpeed {
		bulk = 512
	}
	bus.ConfigureEndpoint(f.ep, usb.EndpointBulk, true, true, bulk)
	bus.ArmOut(f.ep)
}

func (f *mockVendorDebugFn) OnSetup(bus composite.Bus, setup usb.SetupPacket) bool {
	// Custom vendor ping request on interface: RequestType=0xC1, Request=0x55
	if setup.RequestType == 0xC1 && setup.Request == 0x55 {
		f.txReply[0] = 0xAA
		bus.EP0Send(f.txReply[:1], setup.Length)
		return true
	}
	// Custom vendor SOF toggle: RequestType=0x41, Request=0x56
	if setup.RequestType == 0x41 && setup.Request == 0x56 {
		bus.WantSOF(setup.Value != 0)
		bus.EP0Ack()
		return true
	}
	return false
}

func (f *mockVendorDebugFn) OnEP0Data(bus composite.Bus, _ []byte) {
	bus.EP0Ack()
}

func (f *mockVendorDebugFn) OnTransfer(bus composite.Bus, ep uint8, dirIn bool, data []byte) {
	if ep != f.ep || dirIn {
		return
	}
	f.rxLen = copy(f.rxBuf[:], data)
	// Echo `$OK#9a` back on debug IN endpoint
	n := copy(f.txReply[:], "$OK#9a")
	bus.Send(f.ep, f.txReply[:n], true)
	bus.ArmOut(f.ep)
}

func (f *mockVendorDebugFn) OnSOF(_ composite.Bus) {
	f.sofTicks++
}

// mockHIDFn simulates a USB HID function with an interface-scoped Report
// Descriptor (0x22) and multi-stage EP0 OUT SET_REPORT (0x09).
type mockHIDFn struct {
	iface      uint8
	inEP       uint8
	reportDesc []byte
	lastReport [16]byte
	lastRepLen int
}

func (h *mockHIDFn) Bind(a *composite.Allocator) error {
	iface, err := a.AllocInterfaces(1)
	if err != nil {
		return err
	}
	ep, err := a.AllocEndpoint(true, false)
	if err != nil {
		return err
	}
	h.iface = iface
	h.inEP = ep
	return nil
}

func (h *mockHIDFn) AppendDescriptors(w *composite.DescWriter, _ bool) {
	repLen := uint16(len(h.reportDesc))
	// HID Interface (class 0x03) + 9-byte HID descriptor + 7-byte Interrupt IN EP
	w.Put9(9, 0x04, h.iface, 0, 1, 0x03, 0x00, 0x00, 0)
	w.Put9(9, 0x21, 0x11, 0x01, 0x00, 0x01, 0x22, byte(repLen), byte(repLen>>8))
	w.Put7(7, 0x05, 0x80|h.inEP, 0x03, 16, 0x00, 10)
}

func (h *mockHIDFn) OnReset() {}

func (h *mockHIDFn) OnConfigured(bus composite.Bus, _ bool) {
	bus.ConfigureEndpoint(h.inEP, usb.EndpointInterrupt, true, false, 16)
}

func (h *mockHIDFn) OnSetup(bus composite.Bus, setup usb.SetupPacket) bool {
	// Standard interface-scoped GET_DESCRIPTOR (HID Report Descriptor 0x22).
	if setup.RequestType == 0x81 && setup.Request == 0x06 && uint8(setup.Value>>8) == 0x22 {
		bus.EP0Send(h.reportDesc, setup.Length)
		return true
	}
	// HID class SET_REPORT (0x21, Request=0x09) -> claims EP0 OUT data stage.
	if setup.RequestType == 0x21 && setup.Request == 0x09 && setup.Length > 0 {
		bus.EP0AcceptOut(h)
		return true
	}
	return false
}

func (h *mockHIDFn) OnEP0Data(bus composite.Bus, data []byte) {
	h.lastRepLen = copy(h.lastReport[:], data)
	bus.EP0Ack()
}

func (h *mockHIDFn) OnTransfer(_ composite.Bus, _ uint8, _ bool, _ []byte) {}
func (h *mockHIDFn) OnSOF(_ composite.Bus)                                 {}

func TestCompositeCDCAndVendorBulkWinUSB(t *testing.T) {
	composite.ResetAutoFunctions()
	var rxCDC, txCDC [128]byte
	mock := &mockController{speed: usb.HighSpeed}

	var dev composite.Device[*mockController]
	dev.Init(mock, composite.DeviceConfig{
		VendorID:     0x2341,
		ProductID:    0x0266,
		Manufacturer: "SiGo",
		Product:      "SiGo Composite",
	})

	var cdcFn cdc.Function[*mockController]
	cdcFn.Init(&dev, cdc.PortConfig{
		Name:     "stdio",
		RXBuffer: rxCDC[:],
		TXBuffer: txCDC[:],
	})
	if err := dev.Register(&cdcFn); err != nil {
		t.Fatalf("Register(cdc): %v", err)
	}

	const testGUID = "{CDB3B5AD-293B-4663-AA36-1AAE46463776}"
	dbgFn := mockVendorDebugFn{guid: testGUID, isDebug: true}
	if err := dev.Register(&dbgFn); err != nil {
		t.Fatalf("Register(dbg): %v", err)
	}
	if err := dev.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if dbgFn.iface != 2 || dbgFn.ep != 3 || dbgFn.strIdx != 5 {
		t.Fatalf("unexpected debug allocation: iface=%d ep=%d str=%d", dbgFn.iface, dbgFn.ep, dbgFn.strIdx)
	}

	// 1. Device descriptor must advertise USB 2.01 (0x0201) when WinUSB is enabled.
	devDesc := getDesc(mock, 0x01, 0)
	if len(devDesc) != 18 || binary.LittleEndian.Uint16(devDesc[2:4]) != 0x0201 {
		t.Fatalf("expected bcdUSB=0x0201, got % x", devDesc)
	}

	// 2. Configuration descriptor must stitch CDC (66B) + Vendor Bulk (23B) = 98B, 3 interfaces.
	cfgDesc := getDesc(mock, 0x02, 0)
	if len(cfgDesc) != 9+66+23 || cfgDesc[4] != 3 {
		t.Fatalf("unexpected config len=%d bNumInterfaces=%d", len(cfgDesc), cfgDesc[4])
	}

	// 3. BOS descriptor (0x0F) must advertise MS OS 2.0 Platform Capability (33 bytes).
	bos := getDesc(mock, 0x0F, 0)
	if len(bos) != 33 || bos[1] != 0x0F || bos[4] != 1 {
		t.Fatalf("unexpected BOS descriptor: % x", bos)
	}
	msosTotalLen := binary.LittleEndian.Uint16(bos[29:31])
	vendorCode := bos[31]
	if vendorCode != 0x20 || msosTotalLen == 0 {
		t.Fatalf("unexpected BOS MSOS len=%d vendorCode=0x%02x", msosTotalLen, vendorCode)
	}

	// 4. Fetch MS OS 2.0 Descriptor Set via Vendor control request (0xC0, vendorCode, wIndex=7).
	mock.sentLen = 0
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{
		RequestType: 0xC0,
		Request:     vendorCode,
		Index:       0x0007,
		Length:      0xFFFF,
	})
	msos := append([]byte(nil), mock.sentBuf[:mock.sentLen]...)
	if uint16(len(msos)) != msosTotalLen || binary.LittleEndian.Uint16(msos[8:10]) != msosTotalLen {
		t.Fatalf("MS OS 2.0 set length=%d headerTotal=%d, want %d", len(msos), binary.LittleEndian.Uint16(msos[8:10]), msosTotalLen)
	}
	// Composite device must contain Function Subset Header (type 0x0002) for bFirstInterface=2
	// followed by Compatible ID "WINUSB" and UTF-16LE DeviceInterfaceGUIDs.
	if binary.LittleEndian.Uint16(msos[12:14]) != 0x0002 || msos[14] != 2 {
		t.Fatalf("expected Function Subset Header for interface 2, got % x", msos[10:18])
	}
	if !bytes.Contains(msos, []byte("WINUSB\x00\x00")) {
		t.Fatalf("MS OS 2.0 set missing WINUSB compatible ID: % x", msos)
	}
	if !bytes.Contains(msos, []byte{'D', 0, 'e', 0, 'v', 0, 'i', 0, 'c', 0, 'e', 0}) {
		t.Fatalf("MS OS 2.0 set missing UTF-16LE DeviceInterfaceGUIDs property")
	}

	// 5. Verify single-interface WinUSB device omits Function Subset Header per MS OS 2.0 spec.
	singleMock := &mockController{}
	singleDev := composite.New(singleMock, composite.DeviceConfig{})
	singleDbg := mockVendorDebugFn{guid: ""}
	if err := singleDev.Register(&singleDbg); err != nil {
		t.Fatal(err)
	}
	singleBOS := getDesc(singleMock, 0x0F, 0)
	singleLen := binary.LittleEndian.Uint16(singleBOS[29:31])
	// 10-byte Set Header + 20-byte Compatible ID = 30 bytes (no 8-byte Function Subset).
	if singleLen != 30 {
		t.Fatalf("single-interface MS OS 2.0 length = %d, want 30", singleLen)
	}

	// 6. Configure and verify independent endpoint traffic + 0 heap allocations.
	configureDevice(mock)
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: 0x22, Value: 0x01, Index: 0})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)

	var readBuf [16]byte
	pktIn := [4]byte{'$', 'g', '#', '6'}
	allocs := testing.AllocsPerRun(100, func() {
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x80, Request: 0x06, Value: 0x0F00, Length: 64})
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0xC0, Request: vendorCode, Index: 7, Length: 255})
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x80, Request: 0x06, Value: 0x0200, Length: 255})
		mock.cb.OnTransferComplete(mock.cb.Context, 2, false, pktIn[:])
		_, _ = cdcFn.Read(readBuf[:])
		_, _ = cdcFn.WriteString("ok")
		mock.cb.OnTransferComplete(mock.cb.Context, 2, true, nil)
		mock.cb.OnTransferComplete(mock.cb.Context, 3, false, pktIn[:])
		mock.cb.OnTransferComplete(mock.cb.Context, 3, true, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations in composite ISR + I/O path, got %v", allocs)
	}
}

func TestCompositeCDCAndHIDAndEP0OutOwnership(t *testing.T) {
	composite.ResetAutoFunctions()
	mock := &mockController{}
	dev := composite.New(mock, composite.DeviceConfig{})

	var cdcFn cdc.Function[*mockController]
	cdcFn.Init(dev, cdc.PortConfig{Name: "stdio"})
	if err := dev.Register(&cdcFn); err != nil {
		t.Fatal(err)
	}

	hidReport := []byte{0x05, 0x01, 0x09, 0x06, 0xA1, 0x01, 0xC0}
	hidFn := &mockHIDFn{reportDesc: hidReport}
	if err := dev.Register(hidFn); err != nil {
		t.Fatal(err)
	}
	configureDevice(mock)

	// 1. Standard interface-recipient GET_DESCRIPTOR (0x81, HID Report 0x2200) routes to hidFn.
	mock.sentLen = 0
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{
		RequestType: 0x81,
		Request:     0x06,
		Value:       0x2200,
		Index:       uint16(hidFn.iface),
		Length:      64,
	})
	if !bytes.Equal(mock.sentBuf[:mock.sentLen], hidReport) {
		t.Fatalf("HID report descriptor = % x, want % x", mock.sentBuf[:mock.sentLen], hidReport)
	}

	// Unowned interface GET_DESCRIPTOR stalls.
	stalls := mock.stallCount
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{
		RequestType: 0x81,
		Request:     0x06,
		Value:       0x2200,
		Index:       9,
		Length:      64,
	})
	if mock.stallCount != stalls+1 {
		t.Fatal("expected stall for unowned interface GET_DESCRIPTOR")
	}

	// 2. Multi-stage EP0 OUT ownership isolation between HID SET_REPORT and CDC SET_LINE_CODING.
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{
		RequestType: 0x21,
		Request:     0x09, // HID SET_REPORT
		Index:       uint16(hidFn.iface),
		Length:      4,
	})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, false, []byte{0xDE, 0xAD, 0xBE, 0xEF})
	if !bytes.Equal(hidFn.lastReport[:hidFn.lastRepLen], []byte{0xDE, 0xAD, 0xBE, 0xEF}) {
		t.Fatalf("HID SET_REPORT data = % x", hidFn.lastReport[:hidFn.lastRepLen])
	}
	if cdcFn.BaudRate() != 115200 {
		t.Fatalf("CDC line coding corrupted by HID EP0 OUT: %d", cdcFn.BaudRate())
	}

	// Now send CDC SET_LINE_CODING (57600 baud) on interface 0 -> updates CDC without touching HID.
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{
		RequestType: 0x21,
		Request:     0x20,
		Index:       0,
		Length:      7,
	})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, false, []byte{0x00, 0xE1, 0x00, 0x00, 0, 0, 8})
	if cdcFn.BaudRate() != 57600 {
		t.Fatalf("CDC BaudRate = %d, want 57600", cdcFn.BaudRate())
	}
	if !bytes.Equal(hidFn.lastReport[:hidFn.lastRepLen], []byte{0xDE, 0xAD, 0xBE, 0xEF}) {
		t.Fatal("HID report buffer overwritten by CDC SET_LINE_CODING")
	}
}

type failingBindFn struct{}

func (failingBindFn) Bind(a *composite.Allocator) error {
	iface, err := a.AllocInterfaces(2)
	if err != nil {
		return err
	}
	if _, err := a.AllocEndpoint(true, true); err != nil {
		return err
	}
	if _, err := a.AllocString("rolled-back"); err != nil {
		return err
	}
	if err := a.SetWinUSB(iface, ""); err != nil {
		return err
	}
	a.MarkDebug()
	return errors.New("intentional bind failure")
}
func (failingBindFn) AppendDescriptors(*composite.DescWriter, bool) {}
func (failingBindFn) OnReset()                                      {}
func (failingBindFn) OnConfigured(composite.Bus, bool)              {}
func (failingBindFn) OnSetup(composite.Bus, usb.SetupPacket) bool   { return false }
func (failingBindFn) OnEP0Data(composite.Bus, []byte)               {}
func (failingBindFn) OnTransfer(composite.Bus, uint8, bool, []byte) {}
func (failingBindFn) OnSOF(composite.Bus)                           {}

type customBindFn struct {
	bind func(a *composite.Allocator) error
}

func (c customBindFn) Bind(a *composite.Allocator) error             { return c.bind(a) }
func (c customBindFn) AppendDescriptors(*composite.DescWriter, bool) {}
func (c customBindFn) OnReset()                                      {}
func (c customBindFn) OnConfigured(composite.Bus, bool)              {}
func (c customBindFn) OnSetup(composite.Bus, usb.SetupPacket) bool   { return false }
func (c customBindFn) OnEP0Data(composite.Bus, []byte)               {}
func (c customBindFn) OnTransfer(composite.Bus, uint8, bool, []byte) {}
func (c customBindFn) OnSOF(composite.Bus)                           {}

func TestAllocatorLimitsAndRollback(t *testing.T) {
	composite.ResetAutoFunctions()
	mock := &mockController{}
	dev := composite.New(mock, composite.DeviceConfig{MaxEndpoints: 2})

	// 1. Failing Bind must roll back interfaces, endpoints, strings, WinUSB, and MarkDebug.
	if err := dev.Register(failingBindFn{}); err == nil {
		t.Fatal("expected failingBindFn to fail")
	}
	if dev.NumFunctions() != 0 {
		t.Fatalf("NumFunctions = %d after failed Bind, want 0", dev.NumFunctions())
	}
	// Device must still be USB 2.00 (no WinUSB) and stall BOS.
	devDesc := getDesc(mock, 0x01, 0)
	if binary.LittleEndian.Uint16(devDesc[2:4]) != 0x0200 {
		t.Fatalf("bcdUSB not rolled back: % x", devDesc[2:4])
	}
	stalls := mock.stallCount
	getDesc(mock, 0x0F, 0)
	if mock.stallCount != stalls+1 {
		t.Fatal("expected BOS to stall after WinUSB rollback")
	}

	// 2. Subsequent Register receives rolled-back interface 0, EP1 IN, EP1 OUT, and string 4!
	var gotIface, gotInEP, gotOutEP, gotStr uint8
	err := dev.Register(customBindFn{bind: func(a *composite.Allocator) error {
		var err error
		if gotIface, err = a.AllocInterfaces(1); err != nil {
			return err
		}
		// Directional split: IN-only and OUT-only share EP1 cleanly!
		if gotInEP, err = a.AllocEndpoint(true, false); err != nil {
			return err
		}
		if gotOutEP, err = a.AllocEndpoint(false, true); err != nil {
			return err
		}
		gotStr, err = a.AllocString("recovered")
		return err
	}})
	if err != nil {
		t.Fatalf("Register after rollback failed: %v", err)
	}
	if gotIface != 0 || gotInEP != 1 || gotOutEP != 1 || gotStr != 4 {
		t.Fatalf("unexpected IDs after rollback: iface=%d inEP=%d outEP=%d str=%d", gotIface, gotInEP, gotOutEP, gotStr)
	}

	// 3. Exhausting MaxEndpoints=2: EP2 bidirectional succeeds, next endpoint returns ErrOutOfEndpoints.
	err = dev.Register(customBindFn{bind: func(a *composite.Allocator) error {
		ep2, err := a.AllocEndpoint(true, true)
		if err != nil || ep2 != 2 {
			t.Fatalf("expected EP2, got ep=%d err=%v", ep2, err)
		}
		_, err = a.AllocEndpoint(true, false)
		return err
	}})
	if !errors.Is(err, composite.ErrOutOfEndpoints) {
		t.Fatalf("expected ErrOutOfEndpoints, got %v", err)
	}

	// 4. Exhausting MaxInterfaces, MaxStrings, and SetWinUSB validation.
	err = dev.Register(customBindFn{bind: func(a *composite.Allocator) error {
		if wErr := a.SetWinUSB(9, ""); !errors.Is(wErr, composite.ErrInvalidInterface) {
			t.Fatalf("expected ErrInvalidInterface, got %v", wErr)
		}
		_, iErr := a.AllocInterfaces(composite.MaxInterfaces)
		return iErr
	}})
	if !errors.Is(err, composite.ErrTooManyInterfaces) {
		t.Fatalf("expected ErrTooManyInterfaces, got %v", err)
	}

	err = dev.Register(customBindFn{bind: func(a *composite.Allocator) error {
		for range composite.MaxStrings {
			if _, sErr := a.AllocString("s"); sErr != nil {
				return sErr
			}
		}
		return nil
	}})
	if !errors.Is(err, composite.ErrTooManyStrings) {
		t.Fatalf("expected ErrTooManyStrings, got %v", err)
	}
}

func TestSetDebugFrozenIsolationAndSeamlessResume(t *testing.T) {
	composite.ResetAutoFunctions()
	var rxApp, txApp [128]byte
	mock := &mockController{}
	dev := composite.New(mock, composite.DeviceConfig{})

	var appCDC cdc.Function[*mockController]
	appCDC.Init(dev, cdc.PortConfig{
		Name:     "app",
		RXBuffer: rxApp[:],
		TXBuffer: txApp[:],
	})
	if err := dev.Register(&appCDC); err != nil {
		t.Fatal(err)
	}

	dbgFn := &mockVendorDebugFn{isDebug: true}
	if err := dev.Register(dbgFn); err != nil {
		t.Fatal(err)
	}
	_ = dev.Start()
	configureDevice(mock)

	// Open app CDC (DTR=1) and start an in-flight TX packet on EP2.
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: 0x22, Value: 0x01, Index: 0})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)
	if _, err := appCDC.WriteString("before-halt"); err != nil {
		t.Fatal(err)
	}
	if mock.lastSendEP != 2 {
		t.Fatalf("expected app CDC send on EP2, got EP%d", mock.lastSendEP)
	}

	// Subscribe debug function to SOF, then engage SetDebugFrozen(true) (simulating breakpoint halt).
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x41, Request: 0x56, Value: 1, Index: uint16(dbgFn.iface)})
	dev.SetDebugFrozen(true)

	// 1. Debug function (EP3 + vendor setup + SOF) and EP0 descriptors stay completely active!
	armDbgBefore := mock.armOutCount[dbgFn.ep]
	mock.cb.OnTransferComplete(mock.cb.Context, dbgFn.ep, false, []byte("$?#3f"))
	if string(dbgFn.rxBuf[:dbgFn.rxLen]) != "$?#3f" {
		t.Fatalf("debug RX failed while frozen: %q", dbgFn.rxBuf[:dbgFn.rxLen])
	}
	if mock.lastSendEP != dbgFn.ep || string(mock.sentBuf[:mock.sentLen]) != "$OK#9a" {
		t.Fatalf("debug TX failed while frozen: ep=%d data=%q", mock.lastSendEP, mock.sentBuf[:mock.sentLen])
	}
	if mock.armOutCount[dbgFn.ep] != armDbgBefore+1 {
		t.Fatal("debug OUT endpoint was not re-armed while frozen")
	}
	mock.cb.OnSOF(mock.cb.Context)
	if dbgFn.sofTicks != 1 {
		t.Fatalf("debug SOF ticks = %d, want 1", dbgFn.sofTicks)
	}
	if cfg := getDesc(mock, 0x02, 0); len(cfg) == 0 {
		t.Fatal("EP0 GET_DESCRIPTOR failed while frozen")
	}

	// 2. Application CDC (EP2) is isolated: OUT completion does NOT touch app rxBuffer
	//    and does NOT re-arm EP2 OUT (so hardware NAKs subsequent packets during halt).
	armAppBefore := mock.armOutCount[2]
	mock.cb.OnTransferComplete(mock.cb.Context, 2, false, []byte("while-halted"))
	if appCDC.Buffered() != 0 {
		t.Fatalf("paused app rxBuffer modified while frozen: buffered=%d", appCDC.Buffered())
	}
	if mock.armOutCount[2] != armAppBefore {
		t.Fatal("paused app EP2 OUT must not be re-armed while frozen")
	}
	// Host also collects the in-flight app IN packet on EP2 while frozen.
	mock.cb.OnTransferComplete(mock.cb.Context, 2, true, nil)

	// 3. Resume via SetDebugFrozen(false): staged pre-armed OUT packet is delivered,
	//    EP2 OUT re-arms automatically, and deferred EP2 IN completion clears txBusy!
	dev.SetDebugFrozen(false)
	if mock.armOutCount[2] != armAppBefore+1 {
		t.Fatalf("app EP2 OUT was not re-armed on resume: got %d, want %d", mock.armOutCount[2], armAppBefore+1)
	}
	if appCDC.Buffered() != len("while-halted") {
		t.Fatalf("staged pre-armed OUT packet not delivered on resume: buffered=%d, want %d", appCDC.Buffered(), len("while-halted"))
	}

	mock.cb.OnTransferComplete(mock.cb.Context, 2, false, []byte("-after-resume"))
	var gotRX [64]byte
	nRead, _ := appCDC.Read(gotRX[:])
	if string(gotRX[:nRead]) != "while-halted-after-resume" {
		t.Fatalf("app RX stream across freeze/resume = %q, want %q", gotRX[:nRead], "while-halted-after-resume")
	}
	mock.sentLen = 0
	if _, err := appCDC.WriteString("resumed-tx"); err != nil {
		t.Fatal(err)
	}
	if mock.lastSendEP != 2 || string(mock.sentBuf[:mock.sentLen]) != "resumed-tx" {
		t.Fatalf("app TX after resume failed (txBusy stuck?): ep=%d sent=%q", mock.lastSendEP, mock.sentBuf[:mock.sentLen])
	}
}

func TestRegisterAutoFunctionAttachesToExistingCDCDevice(t *testing.T) {
	composite.ResetAutoFunctions()
	defer composite.ResetAutoFunctions()

	autoDbg := &mockVendorDebugFn{guid: "{CDB3B5AD-293B-4663-AA36-1AAE46463776}", isDebug: true}
	if err := composite.RegisterAutoFunction(autoDbg); err != nil {
		t.Fatalf("RegisterAutoFunction: %v", err)
	}

	// Unmodified single-port cdc.Device automatically attaches autoDbg inside Start()!
	mock := &mockController{}
	serialDev := cdc.New(mock, cdc.Config{
		VendorID:  0x2E8A,
		ProductID: 0x0009,
	})
	if err := serialDev.Start(); err != nil {
		t.Fatalf("serialDev.Start: %v", err)
	}

	cfgDesc := getDesc(mock, 0x02, 0)
	if cfgDesc[4] != 3 {
		t.Fatalf("expected 3 interfaces (2 CDC + 1 auto-attached GDB), got %d", cfgDesc[4])
	}
	bos := getDesc(mock, 0x0F, 0)
	if len(bos) != 33 {
		t.Fatalf("expected BOS descriptor from auto-attached WinUSB debug function, got len=%d", len(bos))
	}
}
