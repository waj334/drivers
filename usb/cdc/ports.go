package cdc

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	corehal "pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/usb"
	"pkg.si-go.dev/chip/core/ringbuffer"
	"pkg.si-go.dev/drivers/usb/composite"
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

	notifyMaxPkt = 16
	fsBulkMaxPkt = 64
	hsBulkMaxPkt = 512
)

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

// PortConfig configures one CDC ACM port (or standalone composite CDC Function).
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

	// Debug marks this CDC function as a debug transport so its endpoints stay
	// active when composite.Device.SetDebugFrozen(true) is engaged.
	Debug bool
}

// Function is a single USB CDC-ACM function implementing composite.Function,
// core/hal/uart.UART, io.Reader, io.Writer, and io.StringWriter. It can be
// registered directly onto any composite.Device alongside HID, MIDI, or Vendor
// Bulk functions, or grouped via Ports / Device.
type Function[ControllerT usb.DeviceController] = Port[ControllerT]

// Ports is a USB 2.0 device with one to MaxPorts CDC ACM virtual serial
// ports, each its own composite.Function behind an Interface Association
// Descriptor. It is parameterized over a concrete usb.DeviceController so
// controller calls compile directly without interface dispatch.
//
// Ports runs at full or high speed, whichever the controller negotiated:
// bulk endpoints use 64-byte packets at full speed and 512-byte packets at
// high speed.
type Ports[ControllerT usb.DeviceController] struct {
	comp  composite.Device[ControllerT]
	ports []Port[ControllerT]
}

// Port is one CDC ACM port (and composite.Function) of a USB device. It
// implements composite.Function, core/hal/uart.UART, io.Reader, io.Writer, and
// io.StringWriter.
type Port[ControllerT usb.DeviceController] struct {
	comp *composite.Device[ControllerT]
	cfg  PortConfig

	ctrlIface uint8
	dataIface uint8
	notifyEP  uint8
	dataEP    uint8
	nameIdx   uint8

	expectLineCoding  bool
	touchPending      bool
	touchDispatched   bool
	touchSofRemaining uint8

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

var _ composite.Function = (*Port[usb.DeviceController])(nil)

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

	d.comp.Init(ctrl, composite.DeviceConfig{
		VendorID:     cfg.VendorID,
		ProductID:    cfg.ProductID,
		Manufacturer: cfg.Manufacturer,
		Product:      cfg.Product,
		Serial:       cfg.Serial,
	})
	d.ports = ports[:len(cfgs)]

	for i := range d.ports {
		d.ports[i].Init(&d.comp, cfgs[i])
		if err := d.comp.Register(&d.ports[i]); err != nil {
			return err
		}
	}
	return nil
}

// Composite returns the underlying composite.Device hosting these CDC ports,
// allowing callers to register additional USB functions before Start().
func (d *Ports[ControllerT]) Composite() *composite.Device[ControllerT] {
	return &d.comp
}

// Start initializes the underlying USB device controller and attaches to the bus.
func (d *Ports[ControllerT]) Start() error {
	return d.comp.Start()
}

// Stop detaches from the USB bus and disables the underlying controller.
func (d *Ports[ControllerT]) Stop() {
	d.comp.Stop()
}

// Configured reports whether the host has configured the device.
func (d *Ports[ControllerT]) Configured() bool {
	return d.comp.Configured()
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

// Init prepares p in-place for registration on dev via dev.Register(p).
func (p *Port[ControllerT]) Init(dev *composite.Device[ControllerT], cfg PortConfig) {
	if cfg.TouchBaud == 0 {
		cfg.TouchBaud = 1200
	}
	p.comp = dev
	p.cfg = cfg
	p.ctrlIface = 0
	p.dataIface = 0
	p.notifyEP = 0
	p.dataEP = 0
	p.nameIdx = 0
	p.expectLineCoding = false
	p.touchPending = false
	p.touchDispatched = false
	p.touchSofRemaining = 0
	p.lineState.Store(0)
	p.txBusy.Store(false)
	p.txStalled.Store(false)
	p.lineCoding = [7]byte{0x00, 0xC2, 0x01, 0x00, 0x00, 0x00, 0x08} // 115200 8N1
	p.rxBuffer = ringbuffer.FromBytes(cfg.RXBuffer)
	p.txBuffer = ringbuffer.FromBytes(cfg.TXBuffer)
}

// Bind allocates 2 contiguous interfaces (Control + Data), 1 Interrupt IN
// notification endpoint, 1 Bulk IN/OUT data endpoint pair, and an optional
// interface name string from a.
func (p *Port[ControllerT]) Bind(a *composite.Allocator) error {
	firstIface, err := a.AllocInterfaces(2)
	if err != nil {
		return err
	}
	notifyEP, err := a.AllocEndpoint(true, false)
	if err != nil {
		return err
	}
	dataEP, err := a.AllocEndpoint(true, true)
	if err != nil {
		return err
	}
	strIdx, err := a.AllocString(p.cfg.Name)
	if err != nil {
		return err
	}
	if p.cfg.Debug {
		a.MarkDebug()
	}

	p.ctrlIface = firstIface
	p.dataIface = firstIface + 1
	p.notifyEP = notifyEP
	p.dataEP = dataEP
	p.nameIdx = strIdx
	return nil
}

// AppendDescriptors writes the 66-byte IAD + CDC Control + Functional + Data
// interface descriptors for this port into w.
func (p *Port[ControllerT]) AppendDescriptors(w *composite.DescWriter, highSpeed bool) {
	bulk := uint16(fsBulkMaxPkt)
	interval := byte(16) // ms at full speed
	if highSpeed {
		bulk = hsBulkMaxPkt
		interval = 8 // 2^(8-1) microframes = 16 ms at high speed
	}
	ctl := p.ctrlIface
	data := p.dataIface
	name := p.nameIdx
	ne := p.notifyEP
	de := p.dataEP

	// Interface Association Descriptor (8 bytes)
	w.Put8(8, 0x0B, ctl, 2, 0x02, 0x02, 0x01, name)
	// CDC Control Interface (9 bytes)
	w.Put9(9, 0x04, ctl, 0, 1, 0x02, 0x02, 0x01, name)
	// CDC Header, Call Management, ACM and Union functional descriptors (5+5+4+5 bytes)
	w.Put5(5, 0x24, 0x00, 0x10, 0x01)
	w.Put5(5, 0x24, 0x01, 0x00, data)
	w.Put4(4, 0x24, 0x02, 0x06)
	w.Put5(5, 0x24, 0x06, ctl, data)
	// Notification Interrupt IN endpoint (7 bytes)
	w.Put7(7, 0x05, 0x80|ne, 0x03, notifyMaxPkt, 0x00, interval)
	// CDC Data Interface (9 bytes)
	w.Put9(9, 0x04, data, 0, 2, 0x0A, 0x00, 0x00, 0)
	// Bulk OUT and IN endpoints (7+7 bytes)
	w.Put7(7, 0x05, de, 0x02, byte(bulk), byte(bulk>>8), 0)
	w.Put7(7, 0x05, 0x80|de, 0x02, byte(bulk), byte(bulk>>8), 0)
}

// OnReset resets endpoint transfer state upon USB bus reset.
func (p *Port[ControllerT]) OnReset() {
	p.expectLineCoding = false
	p.txBusy.Store(false)
	p.txStalled.Store(false)
}

// OnConfigured configures and arms the notification and bulk endpoints.
func (p *Port[ControllerT]) OnConfigured(bus composite.Bus, highSpeed bool) {
	bulk := uint16(fsBulkMaxPkt)
	if highSpeed {
		bulk = hsBulkMaxPkt
	}
	bus.ConfigureEndpoint(p.notifyEP, usb.EndpointInterrupt, true, false, notifyMaxPkt)
	bus.ConfigureEndpoint(p.dataEP, usb.EndpointBulk, true, true, bulk)
	bus.ArmOut(p.dataEP)
}

// OnSetup handles CDC ACM class requests addressed to this port's interfaces.
func (p *Port[ControllerT]) OnSetup(bus composite.Bus, setup usb.SetupPacket) bool {
	if (setup.RequestType & 0x60) != 0x20 {
		return false
	}
	switch setup.Request {
	case reqSetLineCoding:
		if setup.Length > 0 {
			p.expectLineCoding = true
			bus.EP0AcceptOut(p)
		} else {
			bus.EP0Ack()
		}
		return true

	case reqGetLineCoding:
		bus.EP0Send(p.lineCoding[:], setup.Length)
		return true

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
			p.scheduleTouch(bus)
		}
		bus.EP0Ack()
		return true

	case reqSendBreak:
		bus.EP0Ack()
		return true

	default:
		return false
	}
}

// OnEP0Data processes the 7-byte SET_LINE_CODING data stage payload.
func (p *Port[ControllerT]) OnEP0Data(bus composite.Bus, data []byte) {
	if !p.expectLineCoding {
		bus.EP0Ack()
		return
	}
	p.expectLineCoding = false
	if len(data) >= 7 {
		copy(p.lineCoding[:], data[:7])
		if p.cfg.OnLineCoding != nil {
			p.cfg.OnLineCoding(p.BaudRate(), p.lineCoding[4], p.lineCoding[5], p.lineCoding[6])
		}
		if p.BaudRate() == p.cfg.TouchBaud && (p.lineState.Load()&0x01) == 0 {
			p.scheduleTouch(bus)
		}
	}
	bus.EP0Ack()
}

// OnTransfer handles Bulk IN/OUT data completions and EP0 status-stage IN
// completion for deferred bootloader touch resets.
func (p *Port[ControllerT]) OnTransfer(bus composite.Bus, ep uint8, dirIn bool, data []byte) {
	if ep == epControl {
		if dirIn && p.touchPending {
			p.dispatchTouch(bus)
		}
		return
	}
	if ep != p.dataEP {
		return
	}
	if !dirIn {
		if p.rxBuffer.Cap() > 0 && len(data) > 0 {
			p.rxBuffer.Write(data)
		}
		bus.ArmOut(ep)
		return
	}
	// Host collected an IN packet: clear any prior write-timeout stall.
	p.txStalled.Store(false)
	if p.txBuffer.Cap() > 0 {
		n := p.txBuffer.Read(p.txPacket[:p.bulkMaxPacket()])
		if n > 0 {
			bus.Send(ep, p.txPacket[:n], true)
			return
		}
	}
	p.txBusy.Store(false)
}

// OnSOF counts down the fallback SOF timer for bootloader touch resets.
func (p *Port[ControllerT]) OnSOF(bus composite.Bus) {
	if p.touchPending && !p.touchDispatched {
		if p.touchSofRemaining > 0 {
			p.touchSofRemaining--
		} else {
			p.dispatchTouch(bus)
		}
	}
}

func (p *Port[ControllerT]) scheduleTouch(bus composite.Bus) {
	if p.cfg.OnTouch == nil || p.touchPending || p.touchDispatched {
		return
	}
	p.touchPending = true
	p.touchSofRemaining = 25
	bus.WantSOF(true)
}

func (p *Port[ControllerT]) dispatchTouch(bus composite.Bus) {
	if p.touchDispatched || !p.touchPending {
		return
	}
	fn := p.cfg.OnTouch
	p.touchDispatched = true
	p.touchPending = false
	bus.WantSOF(false)
	if fn == nil {
		return
	}
	bus.Stop()
	fn()
}

func (p *Port[ControllerT]) bulkMaxPacket() uint16 {
	if p.comp != nil && p.comp.Speed() == usb.HighSpeed {
		return hsBulkMaxPkt
	}
	return fsBulkMaxPkt
}

// Connected reports whether the USB host has configured the device and
// asserted DTR on this port.
func (p *Port[ControllerT]) Connected() bool {
	return p.comp != nil && p.comp.Configured() && (p.lineState.Load()&0x01) != 0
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
	if p.comp == nil || (p.comp.DebugFrozen() && !p.cfg.Debug) {
		return
	}
	if !p.txBusy.CompareAndSwap(false, true) {
		return
	}
	n := p.txBuffer.Read(p.txPacket[:p.bulkMaxPacket()])
	if n == 0 {
		p.txBusy.Store(false)
		return
	}
	p.comp.Send(p.dataEP, p.txPacket[:n], true)
}
