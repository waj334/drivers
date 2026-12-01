// Package bluetooth brings up the Bluetooth core of the CYW4343W combo chip
// and provides an HCI (H4/UART) transport to it.
//
// The Bluetooth core is independent of the WLAN core: it is powered by BT_REG_ON
// and attached over a UART. Bring-up downloads a patch RAM image (.hcd file)
// using Broadcom vendor commands, after which the controller speaks standard
// HCI and can be driven by any host stack through ReadPacket and WritePacket.
package bluetooth

import (
	"encoding/binary"
	"io"
	"time"
)

// PacketType is the H4 packet indicator.
type PacketType uint8

const (
	PacketCommand PacketType = 0x01
	PacketACL     PacketType = 0x02
	PacketSCO     PacketType = 0x03
	PacketEvent   PacketType = 0x04
	PacketISO     PacketType = 0x05
)

// HCI opcodes used during bring-up.
const (
	OpReset                = 0x0C03
	OpReadLocalVersion     = 0x1001
	OpReadBDAddr           = 0x1009
	OpVendorWriteBDAddr    = 0xFC01
	OpVendorUpdateBaudRate = 0xFC18
	OpVendorDownloadMini   = 0xFC2E
	OpVendorWriteRAM       = 0xFC4C
	OpVendorLaunchRAM      = 0xFC4E
)

const (
	eventCommandComplete = 0x0E
	eventCommandStatus   = 0x0F

	// DefaultBaudRate is the controller's UART rate after reset.
	DefaultBaudRate = 115200

	defaultCommandTimeout = 2 * time.Second
	maxPacketSize         = 4 + 1024 + 4 // ISO/ACL header plus a generous payload
	pendingPackets        = 8
)

// Config configures the Bluetooth core.
type Config struct {
	// Transport is the UART connected to the BT core. Read may be
	// non-blocking (return 0, nil when no data is available).
	Transport io.ReadWriter

	// Power drives BT_REG_ON. Optional; when nil the core is assumed to be
	// powered already.
	Power func(on bool)

	// SetHostBaudRate reconfigures the host UART. Required when BaudRate is
	// non-zero.
	SetHostBaudRate func(baud uint32) error

	// Patch is the Broadcom/Cypress patch RAM image (.hcd) for the BT core.
	// When empty the controller runs its ROM firmware.
	Patch []byte

	// BaudRate is the operational UART rate set after the patch is applied.
	// Zero keeps DefaultBaudRate. High rates need hardware flow control on
	// the host UART.
	BaudRate uint32

	// Address overrides the public device address (most significant byte
	// first, as printed). Zero keeps the controller's address.
	Address [6]byte

	// CommandTimeout bounds each HCI command. Zero selects 2 seconds.
	CommandTimeout time.Duration
}

// Error is returned when the controller reports a non-zero HCI status.
type Error struct {
	Opcode uint16
	Status uint8
}

func (e *Error) Error() string {
	const hex = "0123456789abcdef"
	b := []byte("bluetooth: command 0x0000 failed: status 0x00")
	for i := 0; i < 4; i++ {
		b[24-i] = hex[(e.Opcode>>(4*i))&0xF]
	}
	b[len(b)-2] = hex[e.Status>>4]
	b[len(b)-1] = hex[e.Status&0xF]
	return string(b)
}

type _error string

func (e _error) Error() string { return string(e) }

const (
	ErrTimeout        _error = "bluetooth: timeout"
	ErrBadPacket      _error = "bluetooth: malformed packet"
	ErrBufferTooSmall _error = "bluetooth: buffer too small"
	ErrBadPatch       _error = "bluetooth: malformed patch image"
	ErrNoBaudControl  _error = "bluetooth: BaudRate requires SetHostBaudRate"
)

type packet struct {
	typ  PacketType
	len  uint16
	data [3 + 255]byte
}

// Device is the CYW4343W Bluetooth controller.
type Device struct {
	cfg Config

	rx    [256]byte // Raw bytes read from the transport but not yet consumed.
	rxLen int

	pending [pendingPackets]packet
	head    int
	count   int

	cmdBuf     [3 + 1 + 255]byte
	evtBuf     [3 + 255]byte
	txBuf      [1 + maxPacketSize]byte
	discardBuf [64]byte
	scratch    [16]byte
}

// New creates a Device for cfg.
func New(cfg Config) *Device {
	var d Device
	d.Init(cfg)
	return &d
}

// Init initializes d in place for cfg without allocating on the heap.
func (d *Device) Init(cfg Config) {
	if cfg.CommandTimeout == 0 {
		cfg.CommandTimeout = defaultCommandTimeout
	}
	*d = Device{cfg: cfg}
}

// Initialize powers the controller, downloads the patch image, and configures
// the UART rate and device address.
func (d *Device) Initialize() error {
	if d.cfg.BaudRate != 0 && d.cfg.BaudRate != DefaultBaudRate && d.cfg.SetHostBaudRate == nil {
		return ErrNoBaudControl
	}

	if d.cfg.Power != nil {
		d.cfg.Power(false)
		time.Sleep(10 * time.Millisecond)
		d.cfg.Power(true)
		// The BT core needs time to boot its ROM after BT_REG_ON.
		time.Sleep(100 * time.Millisecond)
	}

	if d.cfg.SetHostBaudRate != nil {
		if err := d.cfg.SetHostBaudRate(DefaultBaudRate); err != nil {
			return err
		}
	}
	d.drain()

	if _, err := d.Command(OpReset, nil, nil); err != nil {
		return err
	}

	if len(d.cfg.Patch) > 0 {
		if err := d.downloadPatch(d.cfg.Patch); err != nil {
			return err
		}

		// The patched firmware restarts at the default rate.
		if d.cfg.SetHostBaudRate != nil {
			if err := d.cfg.SetHostBaudRate(DefaultBaudRate); err != nil {
				return err
			}
		}
		d.drain()

		if _, err := d.Command(OpReset, nil, nil); err != nil {
			return err
		}
	}

	if d.cfg.BaudRate != 0 && d.cfg.BaudRate != DefaultBaudRate {
		if err := d.SetBaudRate(d.cfg.BaudRate); err != nil {
			return err
		}
	}

	if d.cfg.Address != ([6]byte{}) {
		if err := d.SetAddress(d.cfg.Address); err != nil {
			return err
		}
	}

	return nil
}

// downloadPatch sends the HCD image: Download_Minidriver followed by every
// record of the image (Write_RAM records ending with Launch_RAM).
func (d *Device) downloadPatch(hcd []byte) error {
	if _, err := d.Command(OpVendorDownloadMini, nil, nil); err != nil {
		return err
	}
	// Give the minidriver time to start.
	time.Sleep(50 * time.Millisecond)

	for len(hcd) > 0 {
		if len(hcd) < 3 {
			return ErrBadPatch
		}
		opcode := binary.LittleEndian.Uint16(hcd[0:])
		n := int(hcd[2])
		if 3+n > len(hcd) {
			return ErrBadPatch
		}
		params := hcd[3 : 3+n]
		hcd = hcd[3+n:]

		if _, err := d.Command(opcode, params, nil); err != nil {
			return err
		}

		if opcode == OpVendorLaunchRAM {
			break
		}
	}

	// Wait for the patched firmware to start.
	time.Sleep(250 * time.Millisecond)
	return nil
}

// SetBaudRate changes the controller and host UART rate.
func (d *Device) SetBaudRate(baud uint32) error {
	if d.cfg.SetHostBaudRate == nil {
		return ErrNoBaudControl
	}
	p := d.scratch[:6]
	p[0] = 0
	p[1] = 0
	binary.LittleEndian.PutUint32(p[2:], baud)
	if _, err := d.Command(OpVendorUpdateBaudRate, p, nil); err != nil {
		return err
	}
	if err := d.cfg.SetHostBaudRate(baud); err != nil {
		return err
	}
	// Let the controller settle at the new rate.
	time.Sleep(10 * time.Millisecond)
	d.drain()
	return nil
}

// SetAddress sets the public device address (most significant byte first).
func (d *Device) SetAddress(addr [6]byte) error {
	p := d.scratch[:6]
	for i := 0; i < 6; i++ {
		p[i] = addr[5-i]
	}
	_, err := d.Command(OpVendorWriteBDAddr, p, nil)
	return err
}

// Address returns the public device address (most significant byte first).
func (d *Device) Address() ([6]byte, error) {
	var addr [6]byte
	resp := d.scratch[:7]
	n, err := d.Command(OpReadBDAddr, nil, resp)
	if err != nil {
		return addr, err
	}
	if n < 7 {
		return addr, ErrBadPacket
	}
	for i := 0; i < 6; i++ {
		addr[i] = resp[6-i]
	}
	return addr, nil
}

// LocalVersion holds the Read_Local_Version_Information response.
type LocalVersion struct {
	HCIVersion    uint8
	HCIRevision   uint16
	LMPVersion    uint8
	Manufacturer  uint16
	LMPSubversion uint16
}

// LocalVersion reads the controller version information.
func (d *Device) LocalVersion() (LocalVersion, error) {
	var v LocalVersion
	resp := d.scratch[:9]
	n, err := d.Command(OpReadLocalVersion, nil, resp)
	if err != nil {
		return v, err
	}
	if n < 9 {
		return v, ErrBadPacket
	}
	v.HCIVersion = resp[1]
	v.HCIRevision = binary.LittleEndian.Uint16(resp[2:])
	v.LMPVersion = resp[4]
	v.Manufacturer = binary.LittleEndian.Uint16(resp[5:])
	v.LMPSubversion = binary.LittleEndian.Uint16(resp[7:])
	return v, nil
}

// Command sends an HCI command and waits for its Command Complete or Command
// Status event. The return parameters (starting with the status byte) are
// copied into resp and their length returned. A non-zero status is reported
// as *Error. Packets that arrive while waiting are queued for ReadPacket.
func (d *Device) Command(opcode uint16, params []byte, resp []byte) (int, error) {
	if len(params) > 255 {
		return 0, ErrBufferTooSmall
	}

	b := d.cmdBuf[:4+len(params)]
	b[0] = byte(PacketCommand)
	binary.LittleEndian.PutUint16(b[1:], opcode)
	b[3] = byte(len(params))
	copy(b[4:], params)
	if err := d.write(b); err != nil {
		return 0, err
	}

	deadline := time.Now().Add(d.cfg.CommandTimeout)
	buf := d.evtBuf[:]
	for {
		typ, n, err := d.readPacket(buf, deadline)
		if err != nil {
			return 0, err
		}

		if typ == PacketEvent && n >= 2 {
			evt := buf[:n]
			code := evt[0]
			p := evt[2:]
			switch {
			case code == eventCommandComplete && len(p) >= 3 && binary.LittleEndian.Uint16(p[1:]) == opcode:
				ret := p[3:]
				copied := copy(resp, ret)
				if len(ret) > 0 && ret[0] != 0 {
					return copied, &Error{Opcode: opcode, Status: ret[0]}
				}
				return copied, nil
			case code == eventCommandStatus && len(p) >= 4 && binary.LittleEndian.Uint16(p[2:]) == opcode:
				copied := copy(resp, p[:1])
				if p[0] != 0 {
					return copied, &Error{Opcode: opcode, Status: p[0]}
				}
				return copied, nil
			}
		}

		d.queue(typ, buf[:n])
	}
}

// WritePacket sends an H4 packet (command, ACL, SCO or ISO) to the controller.
// data excludes the packet indicator.
func (d *Device) WritePacket(typ PacketType, data []byte) error {
	if len(data) > maxPacketSize {
		return ErrBufferTooSmall
	}
	b := d.txBuf[:1+len(data)]
	b[0] = byte(typ)
	copy(b[1:], data)
	return d.write(b)
}

// ReadPacket reads the next H4 packet from the controller into buf (without
// the packet indicator). It returns ErrTimeout if no complete packet arrives
// within timeout; a zero timeout polls without waiting for a new packet.
func (d *Device) ReadPacket(buf []byte, timeout time.Duration) (PacketType, int, error) {
	if d.count > 0 {
		slot := &d.pending[d.head]
		typ := slot.typ
		pktLen := int(slot.len)
		if len(buf) < pktLen {
			d.head = (d.head + 1) % pendingPackets
			d.count--
			return typ, 0, ErrBufferTooSmall
		}
		n := copy(buf, slot.data[:pktLen])
		slot.len = 0
		d.head = (d.head + 1) % pendingPackets
		d.count--
		return typ, n, nil
	}
	return d.readPacket(buf, time.Now().Add(timeout))
}

func (d *Device) queue(typ PacketType, data []byte) {
	if d.count == pendingPackets {
		// Drop the oldest packet.
		d.head = (d.head + 1) % pendingPackets
		d.count--
	}
	i := (d.head + d.count) % pendingPackets
	slot := &d.pending[i]
	slot.typ = typ
	n := copy(slot.data[:], data)
	slot.len = uint16(n)
	d.count++
}

func (d *Device) write(b []byte) error {
	for len(b) > 0 {
		n, err := d.cfg.Transport.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// fill reads whatever the transport has available into the receive buffer.
func (d *Device) fill() error {
	if d.rxLen == len(d.rx) {
		return nil
	}
	n, err := d.cfg.Transport.Read(d.rx[d.rxLen:])
	d.rxLen += n
	if err == io.EOF {
		err = nil
	}
	return err
}

// need ensures at least n bytes are buffered, waiting until deadline.
func (d *Device) need(n int, deadline time.Time) error {
	for d.rxLen < n {
		if err := d.fill(); err != nil {
			return err
		}
		if d.rxLen >= n {
			break
		}
		if time.Now().After(deadline) {
			return ErrTimeout
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

func (d *Device) consume(n int) {
	copy(d.rx[:], d.rx[n:d.rxLen])
	d.rxLen -= n
}

// take copies the next n buffered bytes into dst, refilling as needed.
func (d *Device) take(dst []byte, deadline time.Time) error {
	for len(dst) > 0 {
		if err := d.need(1, deadline); err != nil {
			return err
		}
		n := copy(dst, d.rx[:d.rxLen])
		d.consume(n)
		dst = dst[n:]
	}
	return nil
}

func (d *Device) readPacket(buf []byte, deadline time.Time) (PacketType, int, error) {
	// Skip anything that is not a valid packet indicator.
	for {
		if err := d.need(1, deadline); err != nil {
			return 0, 0, err
		}
		typ := PacketType(d.rx[0])
		if typ >= PacketACL && typ <= PacketISO {
			break
		}
		d.consume(1)
	}

	typ := PacketType(d.rx[0])
	var hdrLen int
	switch typ {
	case PacketEvent:
		hdrLen = 2
	case PacketSCO:
		hdrLen = 3
	default: // ACL, ISO
		hdrLen = 4
	}

	if err := d.need(1+hdrLen, deadline); err != nil {
		return 0, 0, err
	}
	hdr := d.rx[1 : 1+hdrLen]
	var payload int
	switch typ {
	case PacketEvent:
		payload = int(hdr[1])
	case PacketSCO:
		payload = int(hdr[2])
	case PacketACL:
		payload = int(binary.LittleEndian.Uint16(hdr[2:]))
	case PacketISO:
		payload = int(binary.LittleEndian.Uint16(hdr[2:]) & 0x3FFF)
	}

	total := hdrLen + payload
	if total > len(buf) || total > maxPacketSize {
		// Discard the packet so the stream stays in sync.
		d.consume(1)
		for remaining := total; remaining > 0; {
			n := min(remaining, len(d.discardBuf))
			if err := d.take(d.discardBuf[:n], deadline); err != nil {
				return 0, 0, err
			}
			remaining -= n
		}
		return typ, 0, ErrBufferTooSmall
	}

	d.consume(1)
	if err := d.take(buf[:total], deadline); err != nil {
		return 0, 0, err
	}
	return typ, total, nil
}

// drain discards any bytes buffered from before a reset or rate change.
func (d *Device) drain() {
	d.rxLen = 0
	for i := 0; i < 64; i++ {
		n, err := d.cfg.Transport.Read(d.discardBuf[:])
		if n == 0 || err != nil {
			return
		}
	}
}
