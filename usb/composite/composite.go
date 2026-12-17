// Package composite implements a zero-allocation, ISR-safe USB 2.0 composite
// device multiplexer parameterized over a concrete usb.DeviceController.
//
// Multiple independent USB functions (CDC-ACM, HID, MIDI, Vendor Bulk WinUSB,
// etc.) bind conflict-free interface numbers, endpoints, and string descriptors
// through Allocator prior to Start, and share EP0 and hardware endpoints via
// O(1) static routing tables.
package composite

import (
	"sync/atomic"
	"unsafe"

	corehal "pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/usb"
)

const epControl uint8 = 0

// Bus is the controlled view of USB hardware passed to each Function inside
// interrupt-level callbacks.
type Bus interface {
	Speed() usb.Speed
	ConfigureEndpoint(ep uint8, epType usb.EndpointType, in, out bool, maxPkt uint16)
	ArmOut(ep uint8)
	Send(ep uint8, data []byte, zlpIfExact bool)
	SendZLP(ep uint8)
	Stall(ep uint8)
	Stop()

	// EP0 helpers used inside OnSetup / OnEP0Data:
	EP0Send(data []byte, wLength uint16)
	EP0AcceptOut(fn Function) // claims next EP0 OUT data stage packet
	EP0Ack()                  // ZLP status stage
	EP0Stall()

	// Per-function SOF subscription (for example CDC 1200-baud touch timer).
	WantSOF(enabled bool)
}

// Function is implemented by individual USB device classes (CDC, HID, MIDI,
// Vendor Bulk GDB stub, etc.) hosted on a composite Device.
type Function interface {
	Bind(a *Allocator) error
	AppendDescriptors(w *DescWriter, highSpeed bool)
	OnReset()
	OnConfigured(bus Bus, highSpeed bool)
	OnSetup(bus Bus, setup usb.SetupPacket) bool
	OnEP0Data(bus Bus, data []byte)
	OnTransfer(bus Bus, ep uint8, dirIn bool, data []byte)
	OnSOF(bus Bus)
}

// MaxAutoFunctions bounds the number of global auto-attached functions (such as
// `-tags gdbstub`).
const MaxAutoFunctions = 2

var (
	autoFunctions    [MaxAutoFunctions]Function
	numAutoFunctions uint8
)

// RegisterAutoFunction registers a Function that every composite.Device will
// automatically attach inside Start(), allowing optional debug packages (such
// as `-tags gdbstub`) to join an application's existing USB composite device
// with zero changes to user firmware.
func RegisterAutoFunction(fn Function) error {
	if fn == nil {
		return corehal.ErrInvalidParameter
	}
	for i := uint8(0); i < numAutoFunctions; i++ {
		if autoFunctions[i] == fn {
			return nil
		}
	}
	if int(numAutoFunctions) >= MaxAutoFunctions {
		return ErrTooManyFunctions
	}
	autoFunctions[numAutoFunctions] = fn
	numAutoFunctions++
	return nil
}

// ResetAutoFunctions clears any globally registered auto-functions (primarily
// for unit tests).
func ResetAutoFunctions() {
	for i := range autoFunctions {
		autoFunctions[i] = nil
	}
	numAutoFunctions = 0
}

// DeviceConfig configures top-level USB device identity and hardware limits.
type DeviceConfig struct {
	VendorID     uint16
	ProductID    uint16
	BCDDevice    uint16 // Default: 0x0100 (1.00)
	Manufacturer string
	Product      string
	Serial       string // Empty queries ControllerT.SerialNumber

	// MaxEndpoints optionally caps the highest allocatable non-control endpoint
	// number (1..15). Zero defaults to 15.
	MaxEndpoints uint8

	// SelfPowered advertises bit 6 in bmAttributes alongside bit 7.
	SelfPowered bool

	// MaxPowerMA sets bMaxPower in milliamps (2..500). Zero defaults to 500 mA.
	MaxPowerMA uint16

	// MSOSVendorCode overrides the vendor bRequest code advertised in the MS OS
	// 2.0 BOS capability descriptor when any function calls SetWinUSB (default 0x20).
	MSOSVendorCode uint8
}

// Device multiplexes EP0, USB descriptors, and hardware endpoints across up to
// MaxFunctions USB functions over a concrete usb.DeviceController.
type Device[ControllerT usb.DeviceController] struct {
	ctrl ControllerT
	cfg  DeviceConfig

	fns     [MaxFunctions]Function
	numFns  uint8
	started bool

	alloc      allocState
	configured atomic.Uint32

	// Active EP0 multi-stage transfer ownership (-1 when none).
	ep0OutOwner    int8
	ep0StatusOwner int8

	// Currently executing function index during callbacks (-1 outside).
	activeFnIdx int8

	// Per-function SOF subscription bitmask.
	sofWantMask   uint16
	sofExtraCount uint8

	// Debug freeze state: when true, only EP0 standard/BOS/WinUSB requests and
	// functions marked via Allocator.MarkDebug() execute inside the USB ISR.
	debugFrozen      atomic.Bool
	frozenInPending  uint16
	frozenOutPending uint16
	frozenArenaUsed  uint16
	frozenOutOff     [MaxEndpoints]uint16
	frozenOutLen     [MaxEndpoints]uint16
	frozenOutHasData uint16
	frozenOutArena   [512]byte

	// Preallocated ISR scratch buffers so descriptor assembly and EP0 replies
	// never allocate on the heap.
	descWriter    DescWriter
	ep0Scratch    [68]byte
	serialScratch [32]byte
	configDesc    [MaxConfigDescLen]byte
	msos20Desc    [MaxMSOS20DescLen]byte
	msos20Len     uint16
}

// Init initializes d in-place bound to ctrl without starting the USB bus or
// allocating on the heap.
func (d *Device[ControllerT]) Init(ctrl ControllerT, cfg DeviceConfig) {
	if cfg.VendorID == 0 {
		cfg.VendorID = 0x2341
	}
	if cfg.ProductID == 0 {
		cfg.ProductID = 0x8036
	}
	if cfg.Manufacturer == "" {
		cfg.Manufacturer = "SiGo"
	}
	if cfg.Product == "" {
		cfg.Product = "SiGo USB Device"
	}

	d.ctrl = ctrl
	d.cfg = cfg
	for i := range d.fns {
		d.fns[i] = nil
	}
	d.numFns = 0
	d.started = false
	d.alloc.reset(cfg.MaxEndpoints, cfg.MSOSVendorCode)
	d.configured.Store(0)
	d.ep0OutOwner = -1
	d.ep0StatusOwner = -1
	d.activeFnIdx = -1
	d.sofWantMask = 0
	d.sofExtraCount = 0
	d.debugFrozen.Store(false)
	d.frozenInPending = 0
	d.frozenOutPending = 0
	d.frozenArenaUsed = 0
	d.frozenOutHasData = 0
	d.msos20Len = 0

	ctrl.SetCallbacks(usb.DeviceCallbacks{
		Context:            unsafe.Pointer(d),
		OnBusReset:         deviceBusResetThunk[ControllerT],
		OnSOF:              deviceSOFThunk[ControllerT],
		OnSetup:            deviceSetupThunk[ControllerT],
		OnTransferComplete: deviceTransferCompleteThunk[ControllerT],
	})
}

// New creates and initializes a composite USB Device bound to ctrl.
func New[ControllerT usb.DeviceController](ctrl ControllerT, cfg DeviceConfig) *Device[ControllerT] {
	d := &Device[ControllerT]{}
	d.Init(ctrl, cfg)
	return d
}

func deviceBusResetThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer) {
	(*Device[ControllerT])(ctx).onBusReset()
}

func deviceSOFThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer) {
	(*Device[ControllerT])(ctx).onSOF()
}

func deviceSetupThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, setup usb.SetupPacket) {
	(*Device[ControllerT])(ctx).onSetup(setup)
}

func deviceTransferCompleteThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, ep uint8, dirIn bool, data []byte) {
	(*Device[ControllerT])(ctx).onTransferComplete(ep, dirIn, data)
}

// Register binds fn's interfaces, endpoints, and strings via Allocator and adds
// fn to d. If fn.Bind returns an error, all partial allocations are rolled back.
func (d *Device[ControllerT]) Register(fn Function) error {
	if fn == nil {
		return corehal.ErrInvalidParameter
	}
	if d.started {
		return ErrAlreadyStarted
	}
	if int(d.numFns) >= MaxFunctions {
		return ErrTooManyFunctions
	}

	fnIdx := d.numFns
	saved := d.alloc
	alloc := Allocator{
		state: &d.alloc,
		fnIdx: fnIdx,
	}
	if err := fn.Bind(&alloc); err != nil {
		d.alloc = saved
		return err
	}

	d.fns[fnIdx] = fn
	d.numFns++
	d.msos20Len = buildMSOS20Set(&d.msos20Desc, &d.alloc)
	return nil
}

// AttachAutoFunctions binds any functions registered via RegisterAutoFunction
// that have not already been registered on d. Start invokes this automatically.
func (d *Device[ControllerT]) AttachAutoFunctions() error {
	for i := uint8(0); i < numAutoFunctions; i++ {
		af := autoFunctions[i]
		if af == nil || d.hasFunction(af) {
			continue
		}
		if err := d.Register(af); err != nil {
			return err
		}
	}
	return nil
}

func (d *Device[ControllerT]) hasFunction(fn Function) bool {
	for i := uint8(0); i < d.numFns; i++ {
		if d.fns[i] == fn {
			return true
		}
	}
	return false
}

// Start binds any pending auto-functions and attaches the USB controller to the bus.
func (d *Device[ControllerT]) Start() error {
	if !d.started {
		prepareDebugControllerStart()
		if err := d.AttachAutoFunctions(); err != nil {
			return err
		}
		bindDebugDevice(d)
		d.msos20Len = buildMSOS20Set(&d.msos20Desc, &d.alloc)
		d.started = true
	}
	if err := d.ctrl.Start(); err != nil {
		return err
	}
	afterDebugControllerStart()
	return nil
}

// Stop detaches from the USB bus and disables the underlying controller.
func (d *Device[ControllerT]) Stop() {
	d.configured.Store(0)
	d.started = false
	d.ctrl.Stop()
}

// Configured reports whether the USB host has selected a non-zero configuration.
func (d *Device[ControllerT]) Configured() bool {
	return d.configured.Load() != 0
}

// NumFunctions returns the number of functions currently registered on d.
func (d *Device[ControllerT]) NumFunctions() int {
	return int(d.numFns)
}

// Controller returns the underlying concrete USB DeviceController.
func (d *Device[ControllerT]) Controller() ControllerT {
	return d.ctrl
}

// SetDebugFrozen freezes or unfreezes non-debug application USB functions.
//
// While frozen is true, EP0 enumeration/BOS/WinUSB requests and functions that
// called Allocator.MarkDebug() remain active inside the USB ISR, while
// application endpoints are not re-armed (so hardware cleanly NAKs host
// transfers without invoking paused application callbacks). When frozen is
// cleared back to false, any deferred IN completions and OUT endpoint re-arms
// are restored so application traffic resumes seamlessly.
func (d *Device[ControllerT]) SetDebugFrozen(frozen bool) {
	if frozen {
		d.debugFrozen.Store(true)
		return
	}
	if !d.debugFrozen.CompareAndSwap(true, false) {
		return
	}

	inPend := d.frozenInPending
	outPend := d.frozenOutPending
	outHasData := d.frozenOutHasData
	d.frozenInPending = 0
	d.frozenOutPending = 0
	d.frozenOutHasData = 0

	for ep := uint8(1); ep < MaxEndpoints; ep++ {
		mask := uint16(1) << ep
		if (outPend & mask) != 0 {
			owner := d.alloc.epOutOwner[ep]
			if (outHasData&mask) != 0 && owner >= 0 && uint8(owner) < d.numFns {
				off := d.frozenOutOff[ep]
				n := d.frozenOutLen[ep]
				d.frozenOutOff[ep] = 0
				d.frozenOutLen[ep] = 0
				prev := d.activeFnIdx
				d.activeFnIdx = owner
				d.fns[owner].OnTransfer(d, ep, false, d.frozenOutArena[off:off+n])
				d.activeFnIdx = prev
			} else {
				d.ctrl.ArmOut(ep)
			}
		}
		if (inPend & mask) != 0 {
			owner := d.alloc.epInOwner[ep]
			if owner >= 0 && uint8(owner) < d.numFns {
				prev := d.activeFnIdx
				d.activeFnIdx = owner
				d.fns[owner].OnTransfer(d, ep, true, nil)
				d.activeFnIdx = prev
			}
		}
	}
	d.frozenArenaUsed = 0
}

// DebugFrozen reports whether non-debug functions are currently frozen.
func (d *Device[ControllerT]) DebugFrozen() bool {
	return d.debugFrozen.Load()
}

func (d *Device[ControllerT]) isFnAllowed(fnIdx int8) bool {
	if fnIdx < 0 || uint8(fnIdx) >= d.numFns {
		return false
	}
	if !d.debugFrozen.Load() {
		return true
	}
	return (d.alloc.debugMask & (uint16(1) << uint8(fnIdx))) != 0
}

// --- Bus implementation on *Device[ControllerT] ---

func (d *Device[ControllerT]) Speed() usb.Speed {
	return d.ctrl.Speed()
}

func (d *Device[ControllerT]) ConfigureEndpoint(ep uint8, epType usb.EndpointType, in, out bool, maxPkt uint16) {
	d.ctrl.ConfigureEndpoint(ep, epType, in, out, maxPkt)
}

func (d *Device[ControllerT]) ArmOut(ep uint8) {
	if ep != epControl && d.debugFrozen.Load() {
		owner := d.alloc.epOutOwner[ep]
		if !d.isFnAllowed(owner) {
			d.frozenOutPending |= uint16(1) << ep
			return
		}
	}
	d.ctrl.ArmOut(ep)
}

func (d *Device[ControllerT]) Send(ep uint8, data []byte, zlpIfExact bool) {
	if ep != epControl && d.debugFrozen.Load() {
		owner := d.alloc.epInOwner[ep]
		if !d.isFnAllowed(owner) {
			return
		}
	}
	d.ctrl.Send(ep, data, zlpIfExact)
}

func (d *Device[ControllerT]) SendZLP(ep uint8) {
	if ep != epControl && d.debugFrozen.Load() {
		owner := d.alloc.epInOwner[ep]
		if !d.isFnAllowed(owner) {
			return
		}
	}
	d.ctrl.SendZLP(ep)
}

func (d *Device[ControllerT]) Stall(ep uint8) {
	d.ctrl.Stall(ep)
}

func (d *Device[ControllerT]) EP0Send(data []byte, wLength uint16) {
	n := len(data)
	zlp := false
	if int(wLength) < n {
		n = int(wLength)
	} else if int(wLength) > n {
		zlp = true
	}
	d.ctrl.ArmOut(epControl)
	d.ctrl.Send(epControl, data[:n], zlp)
}

func (d *Device[ControllerT]) EP0AcceptOut(fn Function) {
	owner := d.activeFnIdx
	if owner < 0 || (uint8(owner) < d.numFns && d.fns[owner] != fn) {
		owner = d.indexOfFunction(fn)
	}
	if owner < 0 {
		d.EP0Stall()
		return
	}
	d.ep0OutOwner = owner
	d.ctrl.ArmOut(epControl)
}

func (d *Device[ControllerT]) EP0Ack() {
	d.ctrl.ArmOut(epControl)
	d.ctrl.SendZLP(epControl)
}

func (d *Device[ControllerT]) EP0Stall() {
	d.ep0OutOwner = -1
	d.ep0StatusOwner = -1
	d.ctrl.Stall(epControl)
}

func (d *Device[ControllerT]) WantSOF(enabled bool) {
	wasEnabled := d.sofWantMask != 0 || d.sofExtraCount > 0
	if d.activeFnIdx >= 0 && uint8(d.activeFnIdx) < d.numFns {
		bit := uint16(1) << uint8(d.activeFnIdx)
		if enabled {
			d.sofWantMask |= bit
		} else {
			d.sofWantMask &^= bit
		}
	} else {
		if enabled {
			d.sofExtraCount++
		} else if d.sofExtraCount > 0 {
			d.sofExtraCount--
		}
	}
	nowEnabled := d.sofWantMask != 0 || d.sofExtraCount > 0
	if nowEnabled != wasEnabled {
		d.ctrl.EnableSOF(nowEnabled)
	}
}

func (d *Device[ControllerT]) indexOfFunction(fn Function) int8 {
	for i := uint8(0); i < d.numFns; i++ {
		if d.fns[i] == fn {
			return int8(i)
		}
	}
	return -1
}

// --- USB Controller Interrupt Callbacks ---

func (d *Device[ControllerT]) onBusReset() {
	d.configured.Store(0)
	d.ep0OutOwner = -1
	d.ep0StatusOwner = -1
	if d.sofWantMask != 0 || d.sofExtraCount != 0 {
		d.sofWantMask = 0
		d.sofExtraCount = 0
		d.ctrl.EnableSOF(false)
	}
	d.frozenInPending = 0
	d.frozenOutPending = 0
	d.frozenArenaUsed = 0
	d.frozenOutHasData = 0

	for i := uint8(0); i < d.numFns; i++ {
		if !d.isFnAllowed(int8(i)) {
			continue
		}
		prev := d.activeFnIdx
		d.activeFnIdx = int8(i)
		d.fns[i].OnReset()
		d.activeFnIdx = prev
	}
	d.ctrl.ConfigureEndpoint(epControl, usb.EndpointControl, true, true, 64)
}

func (d *Device[ControllerT]) onSOF() {
	mask := d.sofWantMask
	for i := uint8(0); i < d.numFns; i++ {
		if (mask&(uint16(1)<<i)) != 0 || d.sofExtraCount > 0 {
			if !d.isFnAllowed(int8(i)) {
				continue
			}
			prev := d.activeFnIdx
			d.activeFnIdx = int8(i)
			d.fns[i].OnSOF(d)
			d.activeFnIdx = prev
		}
	}
}

func (d *Device[ControllerT]) onSetup(setup usb.SetupPacket) {
	// Any new SETUP packet aborts any incomplete prior EP0 stages.
	d.ep0OutOwner = -1
	d.ep0StatusOwner = -1

	reqType := setup.RequestType & 0x60
	switch reqType {
	case 0x00: // Standard
		d.onStandardSetup(setup)
	case 0x20: // Class
		if !d.dispatchSetupToOwner(setup) {
			d.EP0Stall()
		}
	case 0x40: // Vendor
		if d.alloc.hasWinUSB &&
			setup.RequestType == 0xC0 &&
			setup.Request == d.alloc.vendorCode &&
			setup.Index == msos20VendorDescriptorIndex {
			d.EP0Send(d.msos20Desc[:d.msos20Len], setup.Length)
			return
		}
		if !d.dispatchSetupToOwner(setup) {
			d.EP0Stall()
		}
	default:
		d.EP0Stall()
	}
}

func (d *Device[ControllerT]) dispatchSetupToOwner(setup usb.SetupPacket) bool {
	recip := setup.RequestType & 0x1F
	switch recip {
	case 0x01: // Interface recipient
		iface := uint8(setup.Index & 0xFF)
		if iface >= MaxInterfaces {
			return false
		}
		owner := d.alloc.ifaceOwner[iface]
		return d.callFnOnSetup(owner, setup)

	case 0x02: // Endpoint recipient
		ep := uint8(setup.Index & 0x0F)
		if ep == 0 || ep >= MaxEndpoints {
			return false
		}
		owner := d.alloc.epOutOwner[ep]
		if (setup.Index & 0x80) != 0 {
			owner = d.alloc.epInOwner[ep]
		}
		return d.callFnOnSetup(owner, setup)

	case 0x00: // Device recipient: offer to each registered function
		for i := uint8(0); i < d.numFns; i++ {
			if d.callFnOnSetup(int8(i), setup) {
				return true
			}
		}
		return false

	default:
		return false
	}
}

func (d *Device[ControllerT]) callFnOnSetup(owner int8, setup usb.SetupPacket) bool {
	if !d.isFnAllowed(owner) {
		return false
	}
	prev := d.activeFnIdx
	d.activeFnIdx = owner
	handled := d.fns[owner].OnSetup(d, setup)
	d.activeFnIdx = prev
	if handled {
		d.ep0StatusOwner = owner
	}
	return handled
}

func (d *Device[ControllerT]) onStandardSetup(setup usb.SetupPacket) {
	recip := setup.RequestType & 0x1F

	switch setup.Request {
	case 0x00: // GET_STATUS
		d.ep0Scratch[0] = 0
		d.ep0Scratch[1] = 0
		d.EP0Send(d.ep0Scratch[:2], setup.Length)

	case 0x01, 0x03: // CLEAR_FEATURE / SET_FEATURE
		d.ctrl.SendZLP(epControl)

	case 0x05: // SET_ADDRESS
		d.ctrl.SetAddress(uint8(setup.Value & 0x7F))
		d.ctrl.SendZLP(epControl)

	case 0x06: // GET_DESCRIPTOR
		if recip == 0x01 {
			// Interface-scoped GET_DESCRIPTOR (e.g. HID Report Descriptor 0x22).
			if !d.dispatchSetupToOwner(setup) {
				d.EP0Stall()
			}
			return
		}
		d.onGetDescriptor(setup)

	case 0x08: // GET_CONFIGURATION
		d.ep0Scratch[0] = byte(d.configured.Load())
		d.EP0Send(d.ep0Scratch[:1], setup.Length)

	case 0x09: // SET_CONFIGURATION
		cfgVal := uint8(setup.Value & 0xFF)
		d.configured.Store(uint32(cfgVal))
		if cfgVal != 0 {
			highSpeed := d.ctrl.Speed() == usb.HighSpeed
			for i := uint8(0); i < d.numFns; i++ {
				if !d.isFnAllowed(int8(i)) {
					continue
				}
				prev := d.activeFnIdx
				d.activeFnIdx = int8(i)
				d.fns[i].OnConfigured(d, highSpeed)
				d.activeFnIdx = prev
			}
		}
		d.ctrl.SendZLP(epControl)

	case 0x0A: // GET_INTERFACE
		if recip == 0x01 && d.dispatchSetupToOwner(setup) {
			return
		}
		d.ep0Scratch[0] = 0
		d.EP0Send(d.ep0Scratch[:1], setup.Length)

	case 0x0B: // SET_INTERFACE
		if recip == 0x01 && d.dispatchSetupToOwner(setup) {
			return
		}
		d.ctrl.SendZLP(epControl)

	default:
		d.EP0Stall()
	}
}

func (d *Device[ControllerT]) onGetDescriptor(setup usb.SetupPacket) {
	descType := uint8(setup.Value >> 8)
	descIdx := uint8(setup.Value & 0xFF)
	highSpeed := d.ctrl.Speed() == usb.HighSpeed

	switch descType {
	case descDevice:
		d.EP0Send(writeDeviceDescriptor(&d.ep0Scratch, descDevice, d.cfg, d.alloc.hasWinUSB), setup.Length)

	case descConfiguration:
		d.EP0Send(d.buildConfigDescriptor(descConfiguration, highSpeed), setup.Length)

	case descDeviceQualifier, descOtherSpeed:
		// Only a device running at high speed describes its other speed;
		// a full-speed-only device stalls, as USB 2.0 9.6.2 requires.
		if !highSpeed {
			d.EP0Stall()
			return
		}
		if descType == descDeviceQualifier {
			d.EP0Send(writeDeviceDescriptor(&d.ep0Scratch, descDeviceQualifier, d.cfg, d.alloc.hasWinUSB), setup.Length)
		} else {
			d.EP0Send(d.buildConfigDescriptor(descOtherSpeed, false), setup.Length)
		}

	case descBOS:
		if !d.alloc.hasWinUSB {
			d.EP0Stall()
			return
		}
		d.EP0Send(writeBOSDescriptor(&d.ep0Scratch, d.msos20Len, d.alloc.vendorCode), setup.Length)

	case descString:
		switch {
		case descIdx == 0:
			d.EP0Send(langIDDescriptor[:], setup.Length)
		case descIdx == 1:
			d.EP0Send(utf16StringDesc(d.cfg.Manufacturer, &d.ep0Scratch), setup.Length)
		case descIdx == 2:
			d.EP0Send(utf16StringDesc(d.cfg.Product, &d.ep0Scratch), setup.Length)
		case descIdx == 3:
			if d.cfg.Serial != "" {
				d.EP0Send(utf16StringDesc(d.cfg.Serial, &d.ep0Scratch), setup.Length)
			} else {
				n := d.ctrl.SerialNumber(d.serialScratch[:])
				d.EP0Send(utf16StringDescBytes(d.serialScratch[:n], &d.ep0Scratch), setup.Length)
			}
		case descIdx >= firstFunctionStringIndex && descIdx < d.alloc.nextStr && d.alloc.strings[descIdx] != "":
			d.EP0Send(utf16StringDesc(d.alloc.strings[descIdx], &d.ep0Scratch), setup.Length)
		default:
			d.EP0Stall()
		}

	default:
		d.EP0Stall()
	}
}

func (d *Device[ControllerT]) buildConfigDescriptor(descType uint8, highSpeed bool) []byte {
	attrs := byte(0x80)
	if d.cfg.SelfPowered {
		attrs |= 0x40
	}
	maxPower := byte(250) // 500 mA default
	if d.cfg.MaxPowerMA > 0 {
		if d.cfg.MaxPowerMA >= 500 {
			maxPower = 250
		} else {
			maxPower = byte((d.cfg.MaxPowerMA + 1) / 2)
		}
	}

	d.descWriter.Reset(d.configDesc[:])
	// 9-byte configuration header (wTotalLength at [2..3] patched below).
	d.descWriter.Put9(configHdrLen, descType, 0, 0, d.alloc.nextIface, 1, 0, attrs, maxPower)

	for i := uint8(0); i < d.numFns; i++ {
		prev := d.activeFnIdx
		d.activeFnIdx = int8(i)
		d.fns[i].AppendDescriptors(&d.descWriter, highSpeed)
		d.activeFnIdx = prev
	}

	total := uint16(d.descWriter.Len())
	d.configDesc[2] = byte(total)
	d.configDesc[3] = byte(total >> 8)
	return d.configDesc[:total]
}

func (d *Device[ControllerT]) onTransferComplete(ep uint8, dirIn bool, data []byte) {
	if ep == epControl {
		d.onControlComplete(dirIn, data)
		return
	}
	if ep >= MaxEndpoints {
		return
	}

	var owner int8
	if dirIn {
		owner = d.alloc.epInOwner[ep]
	} else {
		owner = d.alloc.epOutOwner[ep]
	}
	if owner < 0 || uint8(owner) >= d.numFns {
		return
	}

	if !d.isFnAllowed(owner) {
		// Target is halted in debug freeze: leave OUT endpoint un-armed so USB
		// hardware cleanly NAKs further host packets without touching paused
		// application buffers, and stage the single pre-armed OUT packet so zero
		// hardware-ACKed bytes are lost across SetDebugFrozen(false).
		mask := uint16(1) << ep
		if dirIn {
			d.frozenInPending |= mask
		} else {
			d.frozenOutPending |= mask
			if (d.frozenOutHasData&mask) == 0 && int(d.frozenArenaUsed)+len(data) <= len(d.frozenOutArena) {
				off := d.frozenArenaUsed
				copy(d.frozenOutArena[off:], data)
				d.frozenOutOff[ep] = off
				d.frozenOutLen[ep] = uint16(len(data))
				d.frozenArenaUsed += uint16(len(data))
				d.frozenOutHasData |= mask
			}
		}
		return
	}

	prev := d.activeFnIdx
	d.activeFnIdx = owner
	d.fns[owner].OnTransfer(d, ep, dirIn, data)
	d.activeFnIdx = prev
}

func (d *Device[ControllerT]) onControlComplete(dirIn bool, data []byte) {
	if dirIn {
		owner := d.ep0StatusOwner
		d.ep0StatusOwner = -1
		if owner >= 0 && d.isFnAllowed(owner) {
			prev := d.activeFnIdx
			d.activeFnIdx = owner
			d.fns[owner].OnTransfer(d, epControl, true, data)
			d.activeFnIdx = prev
		}
		return
	}

	owner := d.ep0OutOwner
	d.ep0OutOwner = -1
	if owner < 0 || !d.isFnAllowed(owner) {
		d.ctrl.ArmOut(epControl)
		return
	}
	prev := d.activeFnIdx
	d.activeFnIdx = owner
	d.fns[owner].OnEP0Data(d, data)
	d.activeFnIdx = prev
}
