package cdc

import (
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	corehal "pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/usb"
	"pkg.si-go.dev/chip/core/ringbuffer"
)

const (
	epControl uint8 = 0
	epNotify  uint8 = 1
	epData    uint8 = 2

	reqSetLineCoding       uint8 = 0x20
	reqGetLineCoding       uint8 = 0x21
	reqSetControlLineState uint8 = 0x22
	reqSendBreak           uint8 = 0x23
)

// Config configures a USB Full-Speed CDC ACM virtual serial device.
type Config struct {
	VendorID     uint16
	ProductID    uint16
	Manufacturer string
	Product      string
	Serial       string

	// Caller-supplied backing buffers (e.g. slices of global fixed-size
	// power-of-two arrays such as [256]byte) for zero-allocation Read/Write over
	// Bulk Endpoint 2. Leave nil/empty for a control-only CDC endpoint.
	RXBuffer []byte
	TXBuffer []byte

	// Optional callbacks invoked from the USB controller's interrupt context.
	OnLineCoding    func(baud uint32, stopBits, parity, dataBits uint8)
	OnLineState     func(dtr, rts bool)
	On1200BaudTouch func()
}

// Device implements a USB 2.0 Full-Speed CDC ACM virtual serial port parameterized
// over a concrete usb.DeviceController implementation so controller calls compile
// directly without interface dispatch.
type Device[ControllerT usb.DeviceController] struct {
	ctrl ControllerT
	cfg  Config

	rxBuffer ringbuffer.RingBuffer
	txBuffer ringbuffer.RingBuffer
	rxMutex  sync.Mutex
	txMutex  sync.Mutex
	txBusy   atomic.Bool
	txPacket [64]byte

	// Scratch buffers stored in Device so control endpoint responses in ISR
	// context never escape to the heap.
	ep0Scratch    [68]byte
	serialScratch [32]byte

	configured        atomic.Uint32
	lineState         atomic.Uint32
	expectLineCoding  bool
	pendingTouch      bool
	touchDispatched   bool
	touchSofRemaining uint8
	lineCoding        [7]byte
}

var (
	cdcLangIDDescriptor = [4]byte{4, 0x03, 0x09, 0x04}

	cdcConfigDescriptor = [75]byte{
	// Configuration Descriptor (9 bytes)
	9, 0x02, 75, 0x00, 2, 1, 0, 0x80, 250,
	// Interface Association Descriptor (8 bytes)
	8, 0x0B, 0, 2, 0x02, 0x02, 0x01, 0,
	// CDC Control Interface 0 (9 bytes)
	9, 0x04, 0, 0, 1, 0x02, 0x02, 0x01, 0,
	// CDC Header Functional Descriptor (5 bytes)
	5, 0x24, 0x00, 0x10, 0x01,
	// CDC Call Management Functional Descriptor (5 bytes)
	5, 0x24, 0x01, 0x00, 0x01,
	// CDC ACM Functional Descriptor (4 bytes) - supports line coding & line state
	4, 0x24, 0x02, 0x06,
	// CDC Union Functional Descriptor (5 bytes)
	5, 0x24, 0x06, 0x00, 0x01,
	// Endpoint 1 Interrupt IN Descriptor (7 bytes)
	7, 0x05, 0x81, 0x03, 16, 0x00, 16,
	// CDC Data Interface 1 (9 bytes)
	9, 0x04, 1, 0, 2, 0x0A, 0x00, 0x00, 0,
	// Endpoint 2 Bulk OUT Descriptor (7 bytes)
	7, 0x05, 0x02, 0x02, 64, 0x00, 0,
	// Endpoint 2 Bulk IN Descriptor (7 bytes)
	7, 0x05, 0x82, 0x02, 64, 0x00, 0,
	}
)

// Init initializes an existing Device in-place (such as a package-level global)
// bound to ctrl without starting the bus or allocating a Device struct on the heap.
func (d *Device[ControllerT]) Init(ctrl ControllerT, cfg Config) {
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
	d.configured.Store(0)
	d.lineState.Store(0)
	d.txBusy.Store(false)
	d.expectLineCoding = false
	d.pendingTouch = false
	d.touchDispatched = false
	d.touchSofRemaining = 0
	d.lineCoding = [7]byte{0x00, 0xC2, 0x01, 0x00, 0x00, 0x00, 0x08} // 115200 8N1

	d.rxBuffer = ringbuffer.FromBytes(cfg.RXBuffer)
	d.txBuffer = ringbuffer.FromBytes(cfg.TXBuffer)

	ctrl.SetCallbacks(usb.DeviceCallbacks{
		Context:            unsafe.Pointer(d),
		OnBusReset:         onBusResetThunk[ControllerT],
		OnSOF:              onSOFThunk[ControllerT],
		OnSetup:            onSetupThunk[ControllerT],
		OnTransferComplete: onTransferCompleteThunk[ControllerT],
	})
}

func onBusResetThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer) {
	(*Device[ControllerT])(ctx).onBusReset()
}

func onSOFThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer) {
	(*Device[ControllerT])(ctx).onSOF()
}

func onSetupThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, setup usb.SetupPacket) {
	(*Device[ControllerT])(ctx).onSetup(setup)
}

func onTransferCompleteThunk[ControllerT usb.DeviceController](ctx unsafe.Pointer, ep uint8, dirIn bool, data []byte) {
	(*Device[ControllerT])(ctx).onTransferComplete(ep, dirIn, data)
}

// New creates a new USB CDC ACM device bound to ctrl without starting the bus.
func New[ControllerT usb.DeviceController](ctrl ControllerT, cfg Config) *Device[ControllerT] {
	d := &Device[ControllerT]{}
	d.Init(ctrl, cfg)
	return d
}

// Start initializes the underlying USB device controller and attaches to the bus.
func (d *Device[ControllerT]) Start() error {
	return d.ctrl.Start()
}

// Stop detaches from the USB bus and disables the underlying controller.
func (d *Device[ControllerT]) Stop() {
	d.configured.Store(0)
	d.ctrl.Stop()
}

// Connected reports whether the USB host has configured the CDC interface and asserted DTR.
func (d *Device[ControllerT]) Connected() bool {
	return d.configured.Load() != 0 && (d.lineState.Load()&0x01) != 0
}

// BaudRate returns the host-configured virtual baud rate.
func (d *Device[ControllerT]) BaudRate() uint32 {
	return uint32(d.lineCoding[0]) |
		uint32(d.lineCoding[1])<<8 |
		uint32(d.lineCoding[2])<<16 |
		uint32(d.lineCoding[3])<<24
}

// Read implements core/hal/uart.UART. It waits (yielding to other goroutines)
// until the host has sent at least one byte, then returns what is buffered.
func (d *Device[ControllerT]) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if d.rxBuffer.Cap() == 0 {
		return 0, corehal.ErrInvalidState
	}
	d.rxMutex.Lock()
	defer d.rxMutex.Unlock()
	for {
		if n := d.rxBuffer.Read(p); n > 0 {
			return n, nil
		}
		runtime.Gosched()
	}
}

// Buffered returns the number of received bytes waiting to be read.
func (d *Device[ControllerT]) Buffered() int {
	return d.rxBuffer.Len()
}

// Flush waits until every queued byte has been handed to the host. It
// returns immediately when no host terminal is connected, matching Write.
func (d *Device[ControllerT]) Flush() error {
	for d.Connected() && (d.txBuffer.Len() > 0 || d.txBusy.Load()) {
		runtime.Gosched()
	}
	return nil
}

// SetBaudRate is accepted and ignored: on a CDC-ACM device the host owns the
// line coding (see BaudRate), and the USB transfer rate does not depend on it.
func (d *Device[ControllerT]) SetBaudRate(hz uint32) error {
	return nil
}

// Write queues p for transmission to the host over USB CDC Bulk IN.
// If no host terminal is connected (unconfigured or DTR deasserted), Write
// returns len(p) immediately so standalone/battery-powered operation never blocks.
func (d *Device[ControllerT]) Write(p []byte) (int, error) {
	if len(p) == 0 || d.txBuffer.Cap() == 0 || !d.Connected() {
		return len(p), nil
	}
	d.txMutex.Lock()
	written := 0
	for written < len(p) {
		if !d.Connected() {
			written = len(p)
			break
		}
		written += d.txBuffer.Write(p[written:])
		d.kickTx()
		if written < len(p) {
			runtime.Gosched()
		}
	}
	d.txMutex.Unlock()
	return written, nil
}

// WriteString queues s for transmission to the host over USB CDC Bulk IN.
func (d *Device[ControllerT]) WriteString(s string) (int, error) {
	if len(s) == 0 || d.txBuffer.Cap() == 0 || !d.Connected() {
		return len(s), nil
	}
	d.txMutex.Lock()
	written := 0
	for written < len(s) {
		if !d.Connected() {
			written = len(s)
			break
		}
		written += d.txBuffer.WriteString(s[written:])
		d.kickTx()
		if written < len(s) {
			runtime.Gosched()
		}
	}
	d.txMutex.Unlock()
	return written, nil
}

func (d *Device[ControllerT]) kickTx() {
	if !d.txBusy.CompareAndSwap(false, true) {
		return
	}
	n := d.txBuffer.Read(d.txPacket[:])
	if n == 0 {
		d.txBusy.Store(false)
		return
	}
	d.ctrl.Send(epData, d.txPacket[:n], true)
}

func (d *Device[ControllerT]) onBusReset() {
	d.configured.Store(0)
	d.txBusy.Store(false)
	d.expectLineCoding = false
	d.ctrl.ConfigureEndpoint(epControl, usb.EndpointControl, true, true, 64)
}

func (d *Device[ControllerT]) onSOF() {
	if d.pendingTouch && !d.touchDispatched {
		if d.touchSofRemaining > 0 {
			d.touchSofRemaining--
		} else {
			d.dispatch1200BaudTouch()
		}
	}
}

func (d *Device[ControllerT]) schedule1200BaudTouch() {
	if d.cfg.On1200BaudTouch == nil || d.pendingTouch {
		return
	}
	d.pendingTouch = true
	d.touchSofRemaining = 25
	d.ctrl.EnableSOF(true)
}

func (d *Device[ControllerT]) dispatch1200BaudTouch() {
	if d.touchDispatched || d.cfg.On1200BaudTouch == nil {
		return
	}
	d.touchDispatched = true
	d.ctrl.Stop()
	d.cfg.On1200BaudTouch()
}

func (d *Device[ControllerT]) ep0Send(data []byte, wLength uint16) {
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

func (d *Device[ControllerT]) buildDeviceDescriptor() []byte {
	b := d.ep0Scratch[:18]
	b[0] = 18
	b[1] = 0x01
	b[2] = 0x00
	b[3] = 0x02 // USB 2.00
	b[4] = 0xEF // Misc
	b[5] = 0x02 // Common
	b[6] = 0x01 // IAD
	b[7] = 64   // bMaxPacketSize0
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

func buildUTF16StringDesc(ascii []byte, dst *[68]byte) []byte {
	n := len(ascii)
	if n > 32 {
		n = 32
	}
	total := 2 + n*2
	dst[0] = byte(total)
	dst[1] = 0x03
	for i := 0; i < n; i++ {
		dst[2+i*2] = ascii[i]
		dst[2+i*2+1] = 0
	}
	return dst[:total]
}

func buildUTF16FromGoString(s string, dst *[68]byte) []byte {
	n := len(s)
	if n > 32 {
		n = 32
	}
	total := 2 + n*2
	dst[0] = byte(total)
	dst[1] = 0x03
	for i := 0; i < n; i++ {
		dst[2+i*2] = s[i]
		dst[2+i*2+1] = 0
	}
	return dst[:total]
}

func (d *Device[ControllerT]) onSetup(setup usb.SetupPacket) {
	switch setup.RequestType & 0x60 {
	case 0x00: // Standard USB request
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
			descType := uint8(setup.Value >> 8)
			descIdx := uint8(setup.Value & 0xFF)
			switch descType {
			case 0x01: // Device
				d.ep0Send(d.buildDeviceDescriptor(), setup.Length)
			case 0x02: // Configuration
				d.ep0Send(cdcConfigDescriptor[:], setup.Length)
			case 0x03: // String
				switch descIdx {
				case 0:
					d.ep0Send(cdcLangIDDescriptor[:], setup.Length)
				case 1:
					d.ep0Send(buildUTF16FromGoString(d.cfg.Manufacturer, &d.ep0Scratch), setup.Length)
				case 2:
					d.ep0Send(buildUTF16FromGoString(d.cfg.Product, &d.ep0Scratch), setup.Length)
				case 3:
					if d.cfg.Serial != "" {
						d.ep0Send(buildUTF16FromGoString(d.cfg.Serial, &d.ep0Scratch), setup.Length)
					} else {
						n := d.ctrl.SerialNumber(d.serialScratch[:])
						d.ep0Send(buildUTF16StringDesc(d.serialScratch[:n], &d.ep0Scratch), setup.Length)
					}
				default:
					d.ctrl.Stall(epControl)
				}
			default:
				d.ctrl.Stall(epControl)
			}
		case 0x08: // GET_CONFIGURATION
			d.ep0Scratch[0] = byte(d.configured.Load())
			d.ep0Send(d.ep0Scratch[:1], setup.Length)
		case 0x09: // SET_CONFIGURATION
			cfgVal := uint8(setup.Value & 0xFF)
			d.configured.Store(uint32(cfgVal))
			if cfgVal != 0 {
				d.ctrl.ConfigureEndpoint(epNotify, usb.EndpointInterrupt, true, false, 16)
				d.ctrl.ConfigureEndpoint(epData, usb.EndpointBulk, true, true, 64)
				d.ctrl.ArmOut(epData)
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

	case 0x20: // CDC Class request
		switch setup.Request {
		case reqSetLineCoding:
			if setup.Length > 0 {
				d.expectLineCoding = true
				d.ctrl.ArmOut(epControl)
			} else {
				d.ctrl.SendZLP(epControl)
			}
		case reqGetLineCoding:
			d.ep0Send(d.lineCoding[:], setup.Length)
		case reqSetControlLineState:
			state := uint8(setup.Value & 0xFF)
			d.lineState.Store(uint32(state))
			dtr := (state & 0x01) != 0
			rts := (state & 0x02) != 0
			if d.cfg.OnLineState != nil {
				d.cfg.OnLineState(dtr, rts)
			}
			if d.BaudRate() == 1200 && !dtr {
				d.schedule1200BaudTouch()
			}
			d.ctrl.SendZLP(epControl)
		case reqSendBreak:
			d.ctrl.SendZLP(epControl)
		default:
			d.ctrl.Stall(epControl)
		}

	default:
		d.ctrl.Stall(epControl)
	}
}

func (d *Device[ControllerT]) onTransferComplete(ep uint8, dirIn bool, data []byte) {
	switch ep {
	case epControl:
		if !dirIn {
			if d.expectLineCoding {
				d.expectLineCoding = false
				if len(data) >= 7 {
					for i := 0; i < 7; i++ {
						d.lineCoding[i] = data[i]
					}
					if d.cfg.OnLineCoding != nil {
						d.cfg.OnLineCoding(d.BaudRate(), d.lineCoding[4], d.lineCoding[5], d.lineCoding[6])
					}
					if d.BaudRate() == 1200 && (d.lineState.Load()&0x01) == 0 {
						d.schedule1200BaudTouch()
					}
				}
				d.ctrl.ArmOut(epControl)
				d.ctrl.SendZLP(epControl)
			} else {
				d.ctrl.ArmOut(epControl)
			}
			return
		}

		// Control IN transfer (or Status IN ZLP) completed.
		if d.pendingTouch {
			d.dispatch1200BaudTouch()
		}

	case epData:
		if !dirIn {
			if d.rxBuffer.Cap() > 0 && len(data) > 0 {
				d.rxBuffer.Write(data)
			}
			d.ctrl.ArmOut(epData)
			return
		}
		if d.txBuffer.Cap() > 0 {
			n := d.txBuffer.Read(d.txPacket[:])
			if n > 0 {
				d.ctrl.Send(epData, d.txPacket[:n], true)
				return
			}
		}
		d.txBusy.Store(false)
	}
}
