package cdc

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	corehal "pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/usb"
	"pkg.si-go.dev/chip/core/ringbuffer"
)

// MaxPorts is the most CDC ACM ports one Ports device carries. Each port
// uses two interfaces and two endpoints after EP0 (notification IN, and a
// bulk IN/OUT pair), so four ports need endpoints 1 to 8.
const MaxPorts = 4

const (
	epControl uint8 = 0

	reqSetLineCoding       uint8 = 0x20
	reqGetLineCoding       uint8 = 0x21
	reqSetControlLineState uint8 = 0x22
	reqSendBreak           uint8 = 0x23

	descDevice          uint8 = 0x01
	descConfiguration   uint8 = 0x02
	descString          uint8 = 0x03
	descDeviceQualifier uint8 = 0x06
	descOtherSpeed      uint8 = 0x07

	// Bytes of configuration descriptor per port: IAD (8), control
	// interface (9), header, call management, ACM and union functional
	// descriptors (5+5+4+5), notification endpoint (7), data interface (9)
	// and two bulk endpoints (14).
	portDescLen   = 66
	configHdrLen  = 9
	maxConfigLen  = configHdrLen + MaxPorts*portDescLen
	notifyMaxPkt  = 16
	fsBulkMaxPkt  = 64
	hsBulkMaxPkt  = 512
	firstNameDesc = 4 // string index of the first port name
)

// notifyEP and dataEP return the endpoint numbers of port i: the
// notification endpoint is 1+2i and the bulk pair 2+2i.
func notifyEP(i int) uint8 { return uint8(1 + 2*i) }
func dataEP(i int) uint8   { return uint8(2 + 2*i) }

// DeviceConfig names the USB device that carries one or more CDC ACM ports.
type DeviceConfig struct {
	VendorID     uint16
	ProductID    uint16
	Manufacturer string
	Product      string

	// Serial is the serial number string. Empty uses the controller's
	// chip-unique SerialNumber.
	Serial string
}

// PortConfig configures one CDC ACM port.
type PortConfig struct {
	// Name is the port's interface string, which hosts show next to the
	// port (for example "stdio" or "debug"). Empty sends none.
	Name string

	// Caller-supplied backing buffers (e.g. slices of global fixed-size
	// power-of-two arrays such as [256]byte) for zero-allocation Read/Write.
	// Leave nil/empty for a port that only signals line state.
	RXBuffer []byte
	TXBuffer []byte

	// Optional callbacks invoked from the USB controller's interrupt context.
	OnLineCoding func(baud uint32, stopBits, parity, dataBits uint8)
	OnLineState  func(dtr, rts bool)

	// OnTouch runs when the host sets the line to TouchBaud and drops DTR,
	// the convention boards use to ask for their bootloader (1200 baud on
	// Arduino-style boards, 134 baud on Teensy). The controller is stopped
	// first. Zero TouchBaud means 1200.
	TouchBaud uint32
	OnTouch   func()

	// WriteTimeout bounds how long Write and Flush wait for the host to drain
	// a full TX buffer before marking the port stalled and dropping output
	// (until the host collects an IN packet). Zero waits indefinitely while
	// Connected.
	WriteTimeout time.Duration
}

// Ports is a USB 2.0 device with one to MaxPorts CDC ACM virtual serial
// ports, each its own function behind an Interface Association
// Descriptor. It is parameterized over a concrete usb.DeviceController so
// controller calls compile directly without interface dispatch.
//
// Ports runs at full or high speed, whichever the controller negotiated:
// bulk endpoints use 64-byte packets at full speed and 512-byte packets at
// high speed.
type Ports[ControllerT usb.DeviceController] struct {
	ctrl  ControllerT
	cfg   DeviceConfig
	ports []Port[ControllerT]

	configured atomic.Uint32

	// expectLineCoding is the port whose SET_LINE_CODING data stage is
	// pending on EP0 OUT, or -1.
	expectLineCoding int8
	// touchPort is the port whose bootloader touch is pending, or -1.
	touchPort         int8
	touchDispatched   bool
	touchSofRemaining uint8

	// Scratch buffers stored in Ports so control endpoint responses in ISR
	// context never escape to the heap.
	ep0Scratch    [68]byte
	serialScratch [32]byte
	configDesc    [maxConfigLen]byte
}

// Port is one CDC ACM port of a Ports device. It implements
// core/hal/uart.UART, io.Reader, io.Writer and io.StringWriter.
type Port[ControllerT usb.DeviceController] struct {
	dev   *Ports[ControllerT]
	index uint8
	cfg   PortConfig

	rxBuffer  ringbuffer.RingBuffer
	txBuffer  ringbuffer.RingBuffer
	rxMutex   sync.Mutex
	txMutex   sync.Mutex
	txBusy    atomic.Bool
	txStalled atomic.Bool
	txPacket  [hsBulkMaxPkt]byte

	lineState  atomic.Uint32
	lineCoding [7]byte
}

var langIDDescriptor = [4]byte{4, 0x03, 0x09, 0x04}

// Init initializes d in-place (such as a package-level global) bound to
// ctrl, with one port per entry of cfgs stored in ports, without starting
// the bus or allocating. ports must have room for len(cfgs) ports, and
// len(cfgs) must be 1 to MaxPorts.
func (d *Ports[ControllerT]) Init(ctrl ControllerT, cfg DeviceConfig, ports []Port[ControllerT], cfgs []PortConfig) error {
	if len(cfgs) == 0 || len(cfgs) > MaxPorts || len(ports) < len(cfgs) {
		return corehal.ErrInvalidParameter
	}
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
		cfg.Product = "SiGo USB CDC"
	}
	d.ctrl = ctrl
	d.cfg = cfg
	d.ports = ports[:len(cfgs)]
	d.configured.Store(0)
	d.expectLineCoding = -1
	d.touchPort = -1
	d.touchDispatched = false
	d.touchSofRemaining = 0

	for i := range d.ports {
		p := &d.ports[i]
		pc := cfgs[i]
		if pc.TouchBaud == 0 {
			pc.TouchBaud = 1200
		}
		p.dev = d
		p.index = uint8(i)
		p.cfg = pc
		p.lineState.Store(0)
		p.txBusy.Store(false)
		p.txStalled.Store(false)
		p.lineCoding = [7]byte{0x00, 0xC2, 0x01, 0x00, 0x00, 0x00, 0x08} // 115200 8N1
		p.rxBuffer = ringbuffer.FromBytes(pc.RXBuffer)
		p.txBuffer = ringbuffer.FromBytes(pc.TXBuffer)
	}

	ctrl.SetCallbacks(usb.DeviceCallbacks{
		Context:            unsafe.Pointer(d),
		OnBusReset:         portsBusResetThunk[ControllerT],
		OnSOF:              portsSOFThunk[ControllerT],
		OnSetup:            portsSetupThunk[ControllerT],
		OnTransferComplete: portsTransferCompleteThunk[ControllerT],
	})
	return nil
}

func portsBusResetThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer) {
	(*Ports[ControllerT])(ctx).onBusReset()
}

func portsSOFThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer) {
	(*Ports[ControllerT])(ctx).onSOF()
}

func portsSetupThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, setup usb.SetupPacket) {
	(*Ports[ControllerT])(ctx).onSetup(setup)
}

func portsTransferCompleteThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, ep uint8, dirIn bool, data []byte) {
	(*Ports[ControllerT])(ctx).onTransferComplete(ep, dirIn, data)
}

// Start initializes the underlying USB device controller and attaches to the bus.
func (d *Ports[ControllerT]) Start() error {
	return d.ctrl.Start()
}

// Stop detaches from the USB bus and disables the underlying controller.
func (d *Ports[ControllerT]) Stop() {
	d.configured.Store(0)
	d.ctrl.Stop()
}

// Configured reports whether the host has configured the device.
func (d *Ports[ControllerT]) Configured() bool {
	return d.configured.Load() != 0
}

// Port returns port i, or nil when there is no such port.
func (d *Ports[ControllerT]) Port(i int) *Port[ControllerT] {
	if i < 0 || i >= len(d.ports) {
		return nil
	}
	return &d.ports[i]
}

// Len returns the number of ports.
func (d *Ports[ControllerT]) Len() int {
	return len(d.ports)
}

func (d *Ports[ControllerT]) bulkMaxPacket() uint16 {
	if d.ctrl.Speed() == usb.HighSpeed {
		return hsBulkMaxPkt
	}
	return fsBulkMaxPkt
}

func (d *Ports[ControllerT]) onBusReset() {
	d.configured.Store(0)
	d.expectLineCoding = -1
	for i := range d.ports {
		d.ports[i].txBusy.Store(false)
		d.ports[i].txStalled.Store(false)
	}
	d.ctrl.ConfigureEndpoint(epControl, usb.EndpointControl, true, true, 64)
}

func (d *Ports[ControllerT]) onSOF() {
	if d.touchPort >= 0 && !d.touchDispatched {
		if d.touchSofRemaining > 0 {
			d.touchSofRemaining--
		} else {
			d.dispatchTouch()
		}
	}
}

func (d *Ports[ControllerT]) scheduleTouch(port int) {
	if d.ports[port].cfg.OnTouch == nil || d.touchPort >= 0 {
		return
	}
	d.touchPort = int8(port)
	d.touchSofRemaining = 25
	d.ctrl.EnableSOF(true)
}

func (d *Ports[ControllerT]) dispatchTouch() {
	if d.touchDispatched || d.touchPort < 0 {
		return
	}
	fn := d.ports[d.touchPort].cfg.OnTouch
	if fn == nil {
		return
	}
	d.touchDispatched = true
	d.ctrl.Stop()
	fn()
}

func (d *Ports[ControllerT]) ep0Send(data []byte, wLength uint16) {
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

// deviceDescriptor writes the device descriptor (descType descDevice) or
// the device qualifier (descDeviceQualifier) into ep0Scratch.
func (d *Ports[ControllerT]) deviceDescriptor(descType uint8) []byte {
	b := d.ep0Scratch[:18]
	b[1] = descType
	b[2] = 0x00
	b[3] = 0x02 // USB 2.00
	b[4] = 0xEF // Miscellaneous
	b[5] = 0x02 // Common class
	b[6] = 0x01 // Interface Association Descriptor
	b[7] = 64   // bMaxPacketSize0
	if descType == descDeviceQualifier {
		b[0] = 10
		b[8] = 1 // bNumConfigurations at the other speed
		b[9] = 0
		return b[:10]
	}
	b[0] = 18
	b[8] = byte(d.cfg.VendorID)
	b[9] = byte(d.cfg.VendorID >> 8)
	b[10] = byte(d.cfg.ProductID)
	b[11] = byte(d.cfg.ProductID >> 8)
	b[12] = 0x00
	b[13] = 0x01 // bcdDevice 1.00
	b[14] = 1    // Manufacturer string index
	b[15] = 2    // Product string index
	b[16] = 3    // SerialNumber string index
	b[17] = 1    // bNumConfigurations
	return b
}

// configDescriptor writes the configuration descriptor for highSpeed into
// configDesc with bDescriptorType descType (descConfiguration, or
// descOtherSpeed for the other-speed configuration).
func (d *Ports[ControllerT]) configDescriptor(descType uint8, highSpeed bool) []byte {
	n := len(d.ports)
	total := configHdrLen + n*portDescLen
	b := d.configDesc[:total]
	bulk := uint16(fsBulkMaxPkt)
	interval := byte(16) // ms at full speed
	if highSpeed {
		bulk = hsBulkMaxPkt
		interval = 8 // 2^(8-1) microframes = 16 ms at high speed
	}

	w := descWriter{b: b}
	w.put9(9, descType, byte(total), byte(total>>8), byte(2*n), 1, 0, 0x80, 250)
	for i := 0; i < n; i++ {
		ctl := byte(2 * i)
		data := ctl + 1
		name := byte(0)
		if d.ports[i].cfg.Name != "" {
			name = byte(firstNameDesc + i)
		}
		ne := notifyEP(i)
		de := dataEP(i)
		// Interface Association Descriptor
		w.put8(8, 0x0B, ctl, 2, 0x02, 0x02, 0x01, name)
		// CDC Control Interface
		w.put9(9, 0x04, ctl, 0, 1, 0x02, 0x02, 0x01, name)
		// CDC Header, Call Management, ACM (line coding and line state)
		// and Union functional descriptors
		w.put5(5, 0x24, 0x00, 0x10, 0x01)
		w.put5(5, 0x24, 0x01, 0x00, data)
		w.put4(4, 0x24, 0x02, 0x06)
		w.put5(5, 0x24, 0x06, ctl, data)
		// Notification Interrupt IN endpoint
		w.put7(7, 0x05, 0x80|ne, 0x03, notifyMaxPkt, 0x00, interval)
		// CDC Data Interface
		w.put9(9, 0x04, data, 0, 2, 0x0A, 0x00, 0x00, 0)
		// Bulk OUT and IN endpoints
		w.put7(7, 0x05, de, 0x02, byte(bulk), byte(bulk>>8), 0)
		w.put7(7, 0x05, 0x80|de, 0x02, byte(bulk), byte(bulk>>8), 0)
	}
	return b
}

// descWriter appends descriptor bytes to b. Building descriptors byte by
// byte, with no slice literals or variadic calls, keeps it free of heap
// allocations in interrupt context.
type descWriter struct {
	b []byte
	n int
}

func (w *descWriter) byte(v byte) {
	w.b[w.n] = v
	w.n++
}

func (w *descWriter) put4(a, b, c, d byte) {
	w.byte(a)
	w.byte(b)
	w.byte(c)
	w.byte(d)
}

func (w *descWriter) put5(a, b, c, d, e byte) {
	w.put4(a, b, c, d)
	w.byte(e)
}

func (w *descWriter) put7(a, b, c, d, e, f, g byte) {
	w.put5(a, b, c, d, e)
	w.byte(f)
	w.byte(g)
}

func (w *descWriter) put8(a, b, c, d, e, f, g, h byte) {
	w.put7(a, b, c, d, e, f, g)
	w.byte(h)
}

func (w *descWriter) put9(a, b, c, d, e, f, g, h, i byte) {
	w.put8(a, b, c, d, e, f, g, h)
	w.byte(i)
}

func utf16StringDesc(s string, dst *[68]byte) []byte {
	n := len(s)
	if n > 32 {
		n = 32
	}
	total := 2 + n*2
	dst[0] = byte(total)
	dst[1] = descString
	for i := 0; i < n; i++ {
		dst[2+i*2] = s[i]
		dst[2+i*2+1] = 0
	}
	return dst[:total]
}

func utf16StringDescBytes(ascii []byte, dst *[68]byte) []byte {
	return utf16StringDesc(unsafe.String(unsafe.SliceData(ascii), len(ascii)), dst)
}

// portForInterface returns the port that owns interface iface, or -1.
func (d *Ports[ControllerT]) portForInterface(iface uint16) int {
	p := int(iface / 2)
	if p >= len(d.ports) {
		return -1
	}
	return p
}

func (d *Ports[ControllerT]) onSetup(setup usb.SetupPacket) {
	switch setup.RequestType & 0x60 {
	case 0x00: // Standard USB request
		d.onStandardSetup(setup)
	case 0x20: // CDC class request, addressed to an interface
		p := d.portForInterface(setup.Index)
		if p < 0 {
			d.ctrl.Stall(epControl)
			return
		}
		d.onClassSetup(p, setup)
	default:
		d.ctrl.Stall(epControl)
	}
}

func (d *Ports[ControllerT]) onStandardSetup(setup usb.SetupPacket) {
	switch setup.Request {
	case 0x00: // GET_STATUS
		d.ep0Scratch[0] = 0
		d.ep0Scratch[1] = 0
		d.ep0Send(d.ep0Scratch[:2], setup.Length)
	case 0x01, 0x03: // CLEAR_FEATURE / SET_FEATURE
		d.ctrl.SendZLP(epControl)
	case 0x05: // SET_ADDRESS
		d.ctrl.SetAddress(uint8(setup.Value & 0x7F))
		d.ctrl.SendZLP(epControl)
	case 0x06: // GET_DESCRIPTOR
		d.onGetDescriptor(setup)
	case 0x08: // GET_CONFIGURATION
		d.ep0Scratch[0] = byte(d.configured.Load())
		d.ep0Send(d.ep0Scratch[:1], setup.Length)
	case 0x09: // SET_CONFIGURATION
		cfgVal := uint8(setup.Value & 0xFF)
		d.configured.Store(uint32(cfgVal))
		if cfgVal != 0 {
			bulk := d.bulkMaxPacket()
			for i := range d.ports {
				d.ctrl.ConfigureEndpoint(notifyEP(i), usb.EndpointInterrupt, true, false, notifyMaxPkt)
				d.ctrl.ConfigureEndpoint(dataEP(i), usb.EndpointBulk, true, true, bulk)
				d.ctrl.ArmOut(dataEP(i))
			}
		}
		d.ctrl.SendZLP(epControl)
	case 0x0A: // GET_INTERFACE
		d.ep0Scratch[0] = 0
		d.ep0Send(d.ep0Scratch[:1], setup.Length)
	case 0x0B: // SET_INTERFACE
		d.ctrl.SendZLP(epControl)
	default:
		d.ctrl.Stall(epControl)
	}
}

func (d *Ports[ControllerT]) onGetDescriptor(setup usb.SetupPacket) {
	descType := uint8(setup.Value >> 8)
	descIdx := uint8(setup.Value & 0xFF)
	highSpeed := d.ctrl.Speed() == usb.HighSpeed
	switch descType {
	case descDevice:
		d.ep0Send(d.deviceDescriptor(descDevice), setup.Length)
	case descConfiguration:
		d.ep0Send(d.configDescriptor(descConfiguration, highSpeed), setup.Length)
	case descDeviceQualifier, descOtherSpeed:
		// Only a device running at high speed describes its other speed;
		// a full-speed-only device stalls, as USB 2.0 9.6.2 requires.
		if !highSpeed {
			d.ctrl.Stall(epControl)
			return
		}
		if descType == descDeviceQualifier {
			d.ep0Send(d.deviceDescriptor(descDeviceQualifier), setup.Length)
		} else {
			d.ep0Send(d.configDescriptor(descOtherSpeed, false), setup.Length)
		}
	case descString:
		switch {
		case descIdx == 0:
			d.ep0Send(langIDDescriptor[:], setup.Length)
		case descIdx == 1:
			d.ep0Send(utf16StringDesc(d.cfg.Manufacturer, &d.ep0Scratch), setup.Length)
		case descIdx == 2:
			d.ep0Send(utf16StringDesc(d.cfg.Product, &d.ep0Scratch), setup.Length)
		case descIdx == 3:
			if d.cfg.Serial != "" {
				d.ep0Send(utf16StringDesc(d.cfg.Serial, &d.ep0Scratch), setup.Length)
			} else {
				n := d.ctrl.SerialNumber(d.serialScratch[:])
				d.ep0Send(utf16StringDescBytes(d.serialScratch[:n], &d.ep0Scratch), setup.Length)
			}
		case int(descIdx) >= firstNameDesc && int(descIdx) < firstNameDesc+len(d.ports) &&
			d.ports[descIdx-firstNameDesc].cfg.Name != "":
			d.ep0Send(utf16StringDesc(d.ports[descIdx-firstNameDesc].cfg.Name, &d.ep0Scratch), setup.Length)
		default:
			d.ctrl.Stall(epControl)
		}
	default:
		d.ctrl.Stall(epControl)
	}
}

func (d *Ports[ControllerT]) onClassSetup(port int, setup usb.SetupPacket) {
	p := &d.ports[port]
	switch setup.Request {
	case reqSetLineCoding:
		if setup.Length > 0 {
			d.expectLineCoding = int8(port)
			d.ctrl.ArmOut(epControl)
		} else {
			d.ctrl.SendZLP(epControl)
		}
	case reqGetLineCoding:
		d.ep0Send(p.lineCoding[:], setup.Length)
	case reqSetControlLineState:
		state := uint8(setup.Value & 0xFF)
		p.lineState.Store(uint32(state))
		p.txStalled.Store(false)
		dtr := (state & 0x01) != 0
		rts := (state & 0x02) != 0
		if p.cfg.OnLineState != nil {
			p.cfg.OnLineState(dtr, rts)
		}
		if p.BaudRate() == p.cfg.TouchBaud && !dtr {
			d.scheduleTouch(port)
		}
		d.ctrl.SendZLP(epControl)
	case reqSendBreak:
		d.ctrl.SendZLP(epControl)
	default:
		d.ctrl.Stall(epControl)
	}
}

func (d *Ports[ControllerT]) onTransferComplete(ep uint8, dirIn bool, data []byte) {
	if ep == epControl {
		d.onControlComplete(dirIn, data)
		return
	}
	i := int(ep-1) / 2
	if i >= len(d.ports) || ep != dataEP(i) {
		return // notification endpoint: nothing to do
	}
	d.ports[i].onDataComplete(dirIn, data)
}

func (d *Ports[ControllerT]) onControlComplete(dirIn bool, data []byte) {
	if dirIn {
		// Control IN transfer (or Status IN ZLP) completed.
		if d.touchPort >= 0 {
			d.dispatchTouch()
		}
		return
	}
	if d.expectLineCoding < 0 {
		d.ctrl.ArmOut(epControl)
		return
	}
	port := int(d.expectLineCoding)
	d.expectLineCoding = -1
	p := &d.ports[port]
	if len(data) >= 7 {
		copy(p.lineCoding[:], data[:7])
		if p.cfg.OnLineCoding != nil {
			p.cfg.OnLineCoding(p.BaudRate(), p.lineCoding[4], p.lineCoding[5], p.lineCoding[6])
		}
		if p.BaudRate() == p.cfg.TouchBaud && (p.lineState.Load()&0x01) == 0 {
			d.scheduleTouch(port)
		}
	}
	d.ctrl.ArmOut(epControl)
	d.ctrl.SendZLP(epControl)
}

func (p *Port[ControllerT]) onDataComplete(dirIn bool, data []byte) {
	ep := dataEP(int(p.index))
	if !dirIn {
		if p.rxBuffer.Cap() > 0 && len(data) > 0 {
			p.rxBuffer.Write(data)
		}
		p.dev.ctrl.ArmOut(ep)
		return
	}
	// Host collected an IN packet: clear any prior write-timeout stall.
	p.txStalled.Store(false)
	if p.txBuffer.Cap() > 0 {
		n := p.txBuffer.Read(p.txPacket[:p.dev.bulkMaxPacket()])
		if n > 0 {
			p.dev.ctrl.Send(ep, p.txPacket[:n], true)
			return
		}
	}
	p.txBusy.Store(false)
}

// Connected reports whether the USB host has configured the device and
// asserted DTR on this port.
func (p *Port[ControllerT]) Connected() bool {
	return p.dev.configured.Load() != 0 && (p.lineState.Load()&0x01) != 0
}

// BaudRate returns the host-configured virtual baud rate.
func (p *Port[ControllerT]) BaudRate() uint32 {
	return uint32(p.lineCoding[0]) |
		uint32(p.lineCoding[1])<<8 |
		uint32(p.lineCoding[2])<<16 |
		uint32(p.lineCoding[3])<<24
}

// Read implements core/hal/uart.UART. It waits (yielding to other goroutines)
// until the host has sent at least one byte, then returns what is buffered.
func (p *Port[ControllerT]) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if p.rxBuffer.Cap() == 0 {
		return 0, corehal.ErrInvalidState
	}
	p.rxMutex.Lock()
	defer p.rxMutex.Unlock()
	for {
		if n := p.rxBuffer.Read(b); n > 0 {
			return n, nil
		}
		runtime.Gosched()
	}
}

// Buffered returns the number of received bytes waiting to be read.
func (p *Port[ControllerT]) Buffered() int {
	return p.rxBuffer.Len()
}

// Flush waits until every queued byte has been handed to the host. It
// returns immediately when no host terminal is connected, matching Write.
func (p *Port[ControllerT]) Flush() error {
	var (
		hasDeadline bool
		deadline    time.Time
		lastNow     time.Time
		frozenSpins int
	)
	for p.Connected() && (p.txBuffer.Len() > 0 || p.txBusy.Load()) {
		if p.cfg.WriteTimeout > 0 {
			if p.txStalled.Load() {
				return nil
			}
			now := time.Now()
			if !hasDeadline {
				hasDeadline = true
				deadline = now.Add(p.cfg.WriteTimeout)
				lastNow = now
			} else if !now.Before(deadline) {
				p.txStalled.Store(true)
				return nil
			} else if now.Equal(lastNow) {
				if frozenSpins++; frozenSpins >= 4096 {
					p.txStalled.Store(true)
					return nil
				}
			} else {
				lastNow = now
				frozenSpins = 0
			}
		}
		runtime.Gosched()
	}
	return nil
}

// SetBaudRate is accepted and ignored: on a CDC-ACM device the host owns the
// line coding (see BaudRate), and the USB transfer rate does not depend on it.
func (p *Port[ControllerT]) SetBaudRate(hz uint32) error {
	return nil
}

// Write queues b for transmission to the host over the port's bulk IN
// endpoint. If no host terminal is connected (unconfigured or DTR
// deasserted), or if WriteTimeout expires without the host collecting packets,
// Write drops remaining bytes and returns len(b) so standalone operation and
// unopened ports never block.
func (p *Port[ControllerT]) Write(b []byte) (int, error) {
	if len(b) == 0 || p.txBuffer.Cap() == 0 || !p.Connected() {
		return len(b), nil
	}
	p.txMutex.Lock()
	written := 0
	var (
		hasDeadline bool
		deadline    time.Time
		lastNow     time.Time
		frozenSpins int
	)
	for written < len(b) {
		if !p.Connected() {
			written = len(b)
			break
		}
		n := p.txBuffer.Write(b[written:])
		written += n
		p.kickTx()
		if written < len(b) {
			if n > 0 {
				hasDeadline = false
				frozenSpins = 0
			} else if p.cfg.WriteTimeout > 0 {
				if p.txStalled.Load() {
					written = len(b)
					break
				}
				now := time.Now()
				if !hasDeadline {
					hasDeadline = true
					deadline = now.Add(p.cfg.WriteTimeout)
					lastNow = now
				} else if !now.Before(deadline) {
					p.txStalled.Store(true)
					written = len(b)
					break
				} else if now.Equal(lastNow) {
					if frozenSpins++; frozenSpins >= 4096 {
						p.txStalled.Store(true)
						written = len(b)
						break
					}
				} else {
					lastNow = now
					frozenSpins = 0
				}
			}
			runtime.Gosched()
		}
	}
	p.txMutex.Unlock()
	return written, nil
}

// WriteString queues s for transmission to the host over the port's bulk
// IN endpoint.
func (p *Port[ControllerT]) WriteString(s string) (int, error) {
	if len(s) == 0 || p.txBuffer.Cap() == 0 || !p.Connected() {
		return len(s), nil
	}
	p.txMutex.Lock()
	written := 0
	var (
		hasDeadline bool
		deadline    time.Time
		lastNow     time.Time
		frozenSpins int
	)
	for written < len(s) {
		if !p.Connected() {
			written = len(s)
			break
		}
		n := p.txBuffer.WriteString(s[written:])
		written += n
		p.kickTx()
		if written < len(s) {
			if n > 0 {
				hasDeadline = false
				frozenSpins = 0
			} else if p.cfg.WriteTimeout > 0 {
				if p.txStalled.Load() {
					written = len(s)
					break
				}
				now := time.Now()
				if !hasDeadline {
					hasDeadline = true
					deadline = now.Add(p.cfg.WriteTimeout)
					lastNow = now
				} else if !now.Before(deadline) {
					p.txStalled.Store(true)
					written = len(s)
					break
				} else if now.Equal(lastNow) {
					if frozenSpins++; frozenSpins >= 4096 {
						p.txStalled.Store(true)
						written = len(s)
						break
					}
				} else {
					lastNow = now
					frozenSpins = 0
				}
			}
			runtime.Gosched()
		}
	}
	p.txMutex.Unlock()
	return written, nil
}

func (p *Port[ControllerT]) kickTx() {
	if !p.txBusy.CompareAndSwap(false, true) {
		return
	}
	n := p.txBuffer.Read(p.txPacket[:p.dev.bulkMaxPacket()])
	if n == 0 {
		p.txBusy.Store(false)
		return
	}
	p.dev.ctrl.Send(dataEP(int(p.index)), p.txPacket[:n], true)
}
