// Package cdc implements USB CDC ACM virtual serial ports.
//
// Device is a single-port USB serial device. Ports carries one to MaxPorts
// ports on one USB device, each a separate CDC ACM function, for boards
// that expose several serial channels (for example stdio and debug).
package cdc

import (
	"time"

	"pkg.si-go.dev/chip/core/hal/usb"
)

// epData is the single-port device's bulk endpoint.
const epData uint8 = 2

// Config configures a single-port USB CDC ACM virtual serial device.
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

	// WriteTimeout bounds how long Write and Flush wait for a stalled host
	// before dropping output. Zero waits indefinitely while Connected.
	WriteTimeout time.Duration
}

// Device implements a USB 2.0 CDC ACM virtual serial port parameterized
// over a concrete usb.DeviceController implementation so controller calls
// compile directly without interface dispatch. It is a Ports device with
// one port.
type Device[ControllerT usb.DeviceController] struct {
	ports Ports[ControllerT]
	port  [1]Port[ControllerT]
	pcfg  [1]PortConfig // stored here so Init slices no local array
}

// Init initializes an existing Device in-place (such as a package-level global)
// bound to ctrl without starting the bus or allocating a Device struct on the heap.
func (d *Device[ControllerT]) Init(ctrl ControllerT, cfg Config) {
	d.pcfg[0] = PortConfig{
		RXBuffer:     cfg.RXBuffer,
		TXBuffer:     cfg.TXBuffer,
		OnLineCoding: cfg.OnLineCoding,
		OnLineState:  cfg.OnLineState,
		TouchBaud:    1200,
		OnTouch:      cfg.On1200BaudTouch,
		WriteTimeout: cfg.WriteTimeout,
	}
	// One port is always within MaxPorts, so Init cannot fail here.
	_ = d.ports.Init(ctrl, DeviceConfig{
		VendorID:     cfg.VendorID,
		ProductID:    cfg.ProductID,
		Manufacturer: cfg.Manufacturer,
		Product:      cfg.Product,
		Serial:       cfg.Serial,
	}, d.port[:], d.pcfg[:])
}

// New creates a new USB CDC ACM device bound to ctrl without starting the bus.
func New[ControllerT usb.DeviceController](ctrl ControllerT, cfg Config) *Device[ControllerT] {
	d := &Device[ControllerT]{}
	d.Init(ctrl, cfg)
	return d
}

// Start initializes the underlying USB device controller and attaches to the bus.
func (d *Device[ControllerT]) Start() error {
	return d.ports.Start()
}

// Stop detaches from the USB bus and disables the underlying controller.
func (d *Device[ControllerT]) Stop() {
	d.ports.Stop()
}

// Connected reports whether the USB host has configured the CDC interface and asserted DTR.
func (d *Device[ControllerT]) Connected() bool {
	return d.port[0].Connected()
}

// BaudRate returns the host-configured virtual baud rate.
func (d *Device[ControllerT]) BaudRate() uint32 {
	return d.port[0].BaudRate()
}

// Read implements core/hal/uart.UART. It waits (yielding to other goroutines)
// until the host has sent at least one byte, then returns what is buffered.
func (d *Device[ControllerT]) Read(p []byte) (int, error) {
	return d.port[0].Read(p)
}

// Buffered returns the number of received bytes waiting to be read.
func (d *Device[ControllerT]) Buffered() int {
	return d.port[0].Buffered()
}

// Flush waits until every queued byte has been handed to the host. It
// returns immediately when no host terminal is connected, matching Write.
func (d *Device[ControllerT]) Flush() error {
	return d.port[0].Flush()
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
	return d.port[0].Write(p)
}

// WriteString queues s for transmission to the host over USB CDC Bulk IN.
func (d *Device[ControllerT]) WriteString(s string) (int, error) {
	return d.port[0].WriteString(s)
}
