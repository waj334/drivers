//go:build esp32c3

package bluetooth

import (
	"encoding/binary"
	"event"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/riscv/platform/espressif/esp32c3"
	"pkg.si-go.dev/chip/riscv/rv32"
	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

const (
	maxPacketSize  = 4 + 512 + 4 // HCI ACL/ISO/Event header + payload
	rxQueuePackets = 24
	pendingPackets = 12
)

type hciPacket struct {
	typ  PacketType
	len  uint16
	data [maxPacketSize]byte
}

var (
	activeBTDevice atomic.Pointer[Device]

	btISR5Func unsafe.Pointer
	btISR5Arg  unsafe.Pointer
	btISR8Func unsafe.Pointer
	btISR8Arg  unsafe.Pointer
)

func disableBTISRs() {
	esp32c3.IrqBtBb.Disable()
	esp32c3.IrqRwbt.Disable()
	esp32c3.IrqRwble.Disable()
}

// BtBbHandler services ESP32-C3 interrupt source 5 (BT_BB).
//
//sigo:export BtBbHandler
//sigo:section .iram1
func BtBbHandler() {
	fn := btISR5Func
	if fn != nil {
		radio.CallISR(fn, btISR5Arg)
	}
}

// RwbtHandler services ESP32-C3 interrupt source 7 (RWBT), which shares
// BTDM logical interrupt vector 5 with BT_BB.
//
//sigo:export RwbtHandler
//sigo:section .iram1
func RwbtHandler() {
	fn := btISR5Func
	if fn != nil {
		radio.CallISR(fn, btISR5Arg)
	}
}

// RwbleHandler services ESP32-C3 interrupt source 8 (RWBLE).
//
//sigo:export RwbleHandler
//sigo:section .iram1
func RwbleHandler() {
	fn := btISR8Func
	if fn != nil {
		radio.CallISR(fn, btISR8Arg)
	}
}

//sigo:export sigoBtSetISR _sigo_bt_set_isr
func sigoBtSetISR(intrNo int32, fn, arg unsafe.Pointer) {
	switch intrNo {
	case 5:
		state := rv32.DisableInterrupts()
		btISR5Func = fn
		btISR5Arg = arg
		rv32.EnableInterrupts(state)
		esp32c3.IrqRwbt.Enable()
		esp32c3.IrqBtBb.Enable()
	case 8:
		state := rv32.DisableInterrupts()
		btISR8Func = fn
		btISR8Arg = arg
		rv32.EnableInterrupts(state)
		esp32c3.IrqRwble.Enable()
	}
}

//sigo:export sigoBtVhciSendAvail _sigo_bt_vhci_send_avail
func sigoBtVhciSendAvail() {
	if d := activeBTDevice.Load(); d != nil {
		d.txInFlight.Store(false)
		d.txEv.Signal()
	}
}

//sigo:export sigoBtVhciRecv _sigo_bt_vhci_recv
func sigoBtVhciRecv(data unsafe.Pointer, length uint16) int32 {
	d := activeBTDevice.Load()
	if d == nil || data == nil || length < 2 {
		return 0
	}
	raw := unsafe.Slice((*byte)(data), int(length))
	d.enqueueVHCI(PacketType(raw[0]), raw[1:])
	return 0
}

//sigo:export sigoBtAssertFail _sigo_bt_assert_fail
func sigoBtAssertFail() {
	panic("esp32/bluetooth: BTDM controller assertion failed")
}

// FactoryMAC returns the factory IEEE public Bluetooth MAC address (BD_ADDR,
// MSB first) derived from ESP32-C3 eFuse BLOCK1.
func FactoryMAC() [6]byte {
	mac, _ := radio.InterfaceMAC(radio.MACBluetooth)
	return mac
}

// Device controls the ESP32-C3 BLE 5.0 subsystem over its internal VHCI
// interface.
type Device struct {
	cfg Config

	mu          sync.Mutex
	cmdMu       sync.Mutex
	txMu        sync.Mutex
	initialized atomic.Bool

	txInFlight atomic.Bool
	txEv       event.Event
	txBuf      [1 + maxPacketSize]byte

	rxEv    event.Event
	rxRing  [rxQueuePackets]hciPacket
	rxHead  int
	rxCount int

	pending [pendingPackets]hciPacket
	pHead   int
	pCount  int

	cmdBuf  [4 + 255]byte
	evtBuf  [maxPacketSize]byte
	scratch [64]byte
}

// New creates an ESP32-C3 BLE controller with the supplied configuration.
// Call Init() (or Initialize()) to power up the radio, start the BLE 5.0
// controller, and perform an HCI Reset.
func New(cfg Config) *Device {
	var d Device
	d.Configure(cfg)
	return &d
}

// NewDefault creates an ESP32-C3 BLE controller with DefaultConfig().
func NewDefault() *Device {
	return New(DefaultConfig())
}

// Configure sets cfg on d prior to Init / Initialize without allocating on the
// heap.
func (d *Device) Configure(cfg Config) {
	def := DefaultConfig()
	if cfg.MaxConnections == 0 {
		cfg.MaxConnections = def.MaxConnections
	} else if cfg.MaxConnections > 10 {
		cfg.MaxConnections = 10
	}
	if cfg.ScanDuplicateListSize == 0 {
		cfg.ScanDuplicateListSize = def.ScanDuplicateListSize
	} else if cfg.ScanDuplicateListSize < 10 {
		cfg.ScanDuplicateListSize = 10
	} else if cfg.ScanDuplicateListSize > 1000 {
		cfg.ScanDuplicateListSize = 1000
	}
	if cfg.ScanDuplicateRefreshSeconds > 1000 {
		cfg.ScanDuplicateRefreshSeconds = 1000
	}
	if cfg.CCAThreshold == 0 {
		cfg.CCAThreshold = def.CCAThreshold
	} else if cfg.CCAThreshold < 20 {
		cfg.CCAThreshold = 20
	} else if cfg.CCAThreshold > 100 {
		cfg.CCAThreshold = 100
	}
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = def.CommandTimeout
	}
	d.cfg = cfg
}

// Init powers on the shared ESP32-C3 2.4 GHz modem & coexistence arbiter,
// starts the BLE 5.0 controller and VHCI transport, and issues an HCI Reset.
func (d *Device) Init() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.initialized.Load() {
		return nil
	}
	if d.cfg.CommandTimeout <= 0 {
		d.Configure(d.cfg)
	}
	if !activeBTDevice.CompareAndSwap(nil, d) {
		return ErrAlreadyInitialized
	}

	d.txInFlight.Store(false)
	state := rv32.DisableInterrupts()
	d.rxHead = 0
	d.rxCount = 0
	d.pHead = 0
	d.pCount = 0
	rv32.EnableInterrupts(state)

	radio.AcquireModem()
	if d.cfg.Debug {
		radio.SetDebug(true)
	}

	rc := cBtInitAll(
		d.cfg.MaxConnections,
		d.cfg.TxPower.espPowerIndex(),
		uint8(d.cfg.TxAntenna),
		uint8(d.cfg.RxAntenna),
		d.cfg.ScanDuplicateListSize,
		d.cfg.ScanDuplicateRefreshSeconds,
		d.cfg.CCAThreshold,
	)
	if rc != 0 {
		disableBTISRs()
		radio.ReleaseModem()
		activeBTDevice.Store(nil)
		return fmt.Errorf("%w: code %d (%#x)", ErrControllerInit, rc, uint32(rc))
	}

	d.initialized.Store(true)

	// Issue standard HCI Reset so the controller enters a clean baseline state.
	if _, err := d.Command(OpReset, nil, nil); err != nil {
		_ = d.closeLocked()
		return err
	}

	if d.cfg.RandomAddress != ([6]byte{}) {
		if err := d.SetRandomAddress(d.cfg.RandomAddress); err != nil {
			_ = d.closeLocked()
			return err
		}
	}

	return nil
}

// Initialize is an alias for Init, matching the initialization method of other
// SiGo HCI Bluetooth drivers (such as cypress/cyw4343w/bluetooth).
func (d *Device) Initialize() error {
	return d.Init()
}

// Close disables the BLE controller, releases its reference on the shared
// 2.4 GHz PHY, and powers down the modem domain if Wi-Fi is not active.
func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closeLocked()
}

func (d *Device) closeLocked() error {
	if !d.initialized.Load() {
		return nil
	}
	d.initialized.Store(false)
	cBtDeinitAll()
	disableBTISRs()
	radio.ReleaseModem()
	activeBTDevice.CompareAndSwap(d, nil)
	return nil
}

// Reset sends an HCI_Reset command to the BLE controller.
func (d *Device) Reset() error {
	_, err := d.Command(OpReset, nil, nil)
	return err
}

func (d *Device) enqueueVHCI(typ PacketType, payload []byte) {
	state := rv32.DisableInterrupts()
	if d.rxCount == rxQueuePackets {
		// Drop oldest unread packet on overflow so fresh HCI responses are never wedged.
		d.rxHead = (d.rxHead + 1) % rxQueuePackets
		d.rxCount--
	}
	idx := (d.rxHead + d.rxCount) % rxQueuePackets
	slot := &d.rxRing[idx]
	slot.typ = typ
	n := copy(slot.data[:], payload)
	slot.len = uint16(n)
	d.rxCount++
	rv32.EnableInterrupts(state)

	d.rxEv.Signal()
}

func (d *Device) dequeueVHCI(buf []byte, deadline time.Time, hasTimeout bool) (PacketType, int, error) {
	for {
		if !d.initialized.Load() {
			return 0, 0, ErrNotInitialized
		}

		d.rxEv.Clear()

		state := rv32.DisableInterrupts()
		if d.rxCount > 0 {
			slot := &d.rxRing[d.rxHead]
			typ := slot.typ
			pktLen := int(slot.len)
			d.rxHead = (d.rxHead + 1) % rxQueuePackets
			d.rxCount--
			if len(buf) < pktLen {
				rv32.EnableInterrupts(state)
				return typ, 0, ErrBufferTooSmall
			}
			n := copy(buf, slot.data[:pktLen])
			slot.len = 0
			rv32.EnableInterrupts(state)
			return typ, n, nil
		}
		rv32.EnableInterrupts(state)

		if !hasTimeout {
			return 0, 0, ErrTimeout
		}
		now := time.Now()
		if !now.Before(deadline) {
			return 0, 0, ErrTimeout
		}
		wait := deadline.Sub(now)
		if wait > 20*time.Millisecond {
			wait = 20 * time.Millisecond
		}
		d.rxEv.WaitTimeout(wait)
	}
}

func (d *Device) queuePending(typ PacketType, payload []byte) {
	state := rv32.DisableInterrupts()
	if d.pCount == pendingPackets {
		d.pHead = (d.pHead + 1) % pendingPackets
		d.pCount--
	}
	idx := (d.pHead + d.pCount) % pendingPackets
	slot := &d.pending[idx]
	slot.typ = typ
	n := copy(slot.data[:], payload)
	slot.len = uint16(n)
	d.pCount++
	rv32.EnableInterrupts(state)
}

func (d *Device) sendH4(typ PacketType, payload []byte, timeout time.Duration) error {
	if !d.initialized.Load() {
		return ErrNotInitialized
	}
	if len(payload) > maxPacketSize {
		return ErrBufferTooSmall
	}
	if timeout <= 0 {
		timeout = d.cfg.CommandTimeout
	}

	d.txMu.Lock()
	defer d.txMu.Unlock()

	deadline := time.Now().Add(timeout)
	for d.txInFlight.Load() || !cBtVhciCanSend() {
		d.txEv.Clear()
		if !d.txInFlight.Load() && cBtVhciCanSend() {
			break
		}
		now := time.Now()
		if !now.Before(deadline) {
			return ErrTimeout
		}
		wait := deadline.Sub(now)
		if wait > 5*time.Millisecond {
			wait = 5 * time.Millisecond
		}
		d.txEv.WaitTimeout(wait)
	}

	total := 1 + len(payload)
	d.txBuf[0] = byte(typ)
	copy(d.txBuf[1:total], payload)
	d.txInFlight.Store(true)
	cBtVhciSend(d.txBuf[:total])
	return nil
}

// WritePacket sends an H4 HCI packet (Command, ACL, SCO, or ISO) to the BLE
// controller. data excludes the 1-byte H4 packet indicator.
func (d *Device) WritePacket(typ PacketType, data []byte) error {
	return d.sendH4(typ, data, d.cfg.CommandTimeout)
}

// ReadPacket reads the next H4 HCI packet from the BLE controller into buf
// (excluding the 1-byte H4 packet indicator). Returns ErrTimeout if no packet
// arrives within timeout; a zero or negative timeout polls without waiting.
func (d *Device) ReadPacket(buf []byte, timeout time.Duration) (PacketType, int, error) {
	if !d.initialized.Load() {
		return 0, 0, ErrNotInitialized
	}

	state := rv32.DisableInterrupts()
	if d.pCount > 0 {
		slot := &d.pending[d.pHead]
		typ := slot.typ
		pktLen := int(slot.len)
		d.pHead = (d.pHead + 1) % pendingPackets
		d.pCount--
		if len(buf) < pktLen {
			rv32.EnableInterrupts(state)
			return typ, 0, ErrBufferTooSmall
		}
		n := copy(buf, slot.data[:pktLen])
		slot.len = 0
		rv32.EnableInterrupts(state)
		return typ, n, nil
	}
	rv32.EnableInterrupts(state)

	if timeout <= 0 {
		return d.dequeueVHCI(buf, time.Time{}, false)
	}
	return d.dequeueVHCI(buf, time.Now().Add(timeout), true)
}

// Command sends an HCI command and waits for its matching Command Complete or
// Command Status event. Return parameters (beginning with the 1-byte HCI
// status) are copied into resp and their byte count is returned. Non-zero HCI
// status codes are returned as *Error. Asynchronous events or ACL packets that
// arrive while waiting are preserved in FIFO order for ReadPacket.
func (d *Device) Command(opcode uint16, params []byte, resp []byte) (int, error) {
	if !d.initialized.Load() {
		return 0, ErrNotInitialized
	}
	if len(params) > 255 {
		return 0, ErrBufferTooSmall
	}

	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()

	hdrAndParams := d.cmdBuf[:3+len(params)]
	binary.LittleEndian.PutUint16(hdrAndParams[0:2], opcode)
	hdrAndParams[2] = byte(len(params))
	copy(hdrAndParams[3:], params)

	if err := d.sendH4(PacketCommand, hdrAndParams, d.cfg.CommandTimeout); err != nil {
		return 0, err
	}

	deadline := time.Now().Add(d.cfg.CommandTimeout)
	buf := d.evtBuf[:]
	for {
		typ, n, err := d.dequeueVHCI(buf, deadline, true)
		if err != nil {
			return 0, err
		}

		if typ == PacketEvent && n >= 2 {
			evt := buf[:n]
			code := evt[0]
			paramLen := int(evt[1])
			if 2+paramLen <= len(evt) {
				p := evt[2 : 2+paramLen]
				switch {
				case code == EventCommandComplete && len(p) >= 3 && binary.LittleEndian.Uint16(p[1:3]) == opcode:
					ret := p[3:]
					copied := copy(resp, ret)
					if len(ret) > 0 && ret[0] != 0 {
						return copied, &Error{Opcode: opcode, Status: ret[0]}
					}
					return copied, nil

				case code == EventCommandStatus && len(p) >= 4 && binary.LittleEndian.Uint16(p[2:4]) == opcode:
					copied := copy(resp, p[:1])
					if p[0] != 0 {
						return copied, &Error{Opcode: opcode, Status: p[0]}
					}
					return copied, nil
				}
			}
		}

		d.queuePending(typ, buf[:n])
	}
}

// Address reads the controller's public Bluetooth Device Address (BD_ADDR,
// most significant byte first) via HCI_Read_BD_ADDR.
func (d *Device) Address() ([6]byte, error) {
	var addr [6]byte
	var resp [7]byte
	n, err := d.Command(OpReadBDAddr, nil, resp[:])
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

// SetRandomAddress sets the controller's LE Random Device Address (most
// significant byte first) via HCI_LE_Set_Random_Address.
func (d *Device) SetRandomAddress(addr [6]byte) error {
	var p [6]byte
	for i := 0; i < 6; i++ {
		p[i] = addr[5-i]
	}
	_, err := d.Command(OpLESetRandomAddress, p[:], nil)
	return err
}

// LocalVersion reads the controller's HCI/LMP version information via
// HCI_Read_Local_Version_Information.
func (d *Device) LocalVersion() (LocalVersion, error) {
	var v LocalVersion
	var resp [9]byte
	n, err := d.Command(OpReadLocalVersion, nil, resp[:])
	if err != nil {
		return v, err
	}
	if n < 9 {
		return v, ErrBadPacket
	}
	v.HCIVersion = resp[1]
	v.HCIRevision = binary.LittleEndian.Uint16(resp[2:4])
	v.LMPVersion = resp[4]
	v.Manufacturer = binary.LittleEndian.Uint16(resp[5:7])
	v.LMPSubversion = binary.LittleEndian.Uint16(resp[7:9])
	return v, nil
}

// ---------------------------------------------------------------------------
// High-Level BLE Advertising & Scanning Helpers
// ---------------------------------------------------------------------------

// SetAdvertisingParams configures legacy BLE advertising parameters via
// HCI_LE_Set_Advertising_Parameters.
func (d *Device) SetAdvertisingParams(p AdvertisingParams) error {
	if p.MinInterval == 0 {
		p.MinInterval = 0x00A0
	}
	if p.MaxInterval < p.MinInterval {
		p.MaxInterval = p.MinInterval
	}
	if p.ChannelMap == 0 {
		p.ChannelMap = AdvChannelAll
	}
	var cmd [15]byte
	binary.LittleEndian.PutUint16(cmd[0:2], p.MinInterval)
	binary.LittleEndian.PutUint16(cmd[2:4], p.MaxInterval)
	cmd[4] = byte(p.Type)
	cmd[5] = byte(p.OwnAddrType)
	cmd[6] = byte(p.PeerAddrType)
	for i := 0; i < 6; i++ {
		cmd[7+i] = p.PeerAddr[5-i]
	}
	cmd[13] = byte(p.ChannelMap)
	cmd[14] = p.FilterPolicy
	_, err := d.Command(OpLESetAdvertisingParameters, cmd[:], nil)
	return err
}

// SetAdvertisingData sets up to 31 bytes of legacy BLE advertising payload via
// HCI_LE_Set_Advertising_Data.
func (d *Device) SetAdvertisingData(ad []byte) error {
	if len(ad) > 31 {
		return ErrBufferTooSmall
	}
	var cmd [32]byte
	cmd[0] = byte(len(ad))
	copy(cmd[1:], ad)
	_, err := d.Command(OpLESetAdvertisingData, cmd[:], nil)
	return err
}

// SetScanResponseData sets up to 31 bytes of legacy BLE scan response payload
// via HCI_LE_Set_Scan_Response_Data.
func (d *Device) SetScanResponseData(ad []byte) error {
	if len(ad) > 31 {
		return ErrBufferTooSmall
	}
	var cmd [32]byte
	cmd[0] = byte(len(ad))
	copy(cmd[1:], ad)
	_, err := d.Command(OpLESetScanResponseData, cmd[:], nil)
	return err
}

// SetAdvertisingEnable starts or stops legacy BLE advertising via
// HCI_LE_Set_Advertising_Enable.
func (d *Device) SetAdvertisingEnable(enable bool) error {
	var cmd [1]byte
	if enable {
		cmd[0] = 1
	}
	_, err := d.Command(OpLESetAdvertisingEnable, cmd[:], nil)
	return err
}

// SetScanParams configures legacy BLE scan parameters via
// HCI_LE_Set_Scan_Parameters.
func (d *Device) SetScanParams(p ScanParams) error {
	if p.Interval == 0 {
		p.Interval = 0x0060
	}
	if p.Window == 0 || p.Window > p.Interval {
		p.Window = p.Interval / 2
		if p.Window < 0x0004 {
			p.Window = 0x0004
		}
	}
	var cmd [7]byte
	cmd[0] = byte(p.Type)
	binary.LittleEndian.PutUint16(cmd[1:3], p.Interval)
	binary.LittleEndian.PutUint16(cmd[3:5], p.Window)
	cmd[5] = byte(p.OwnAddrType)
	cmd[6] = p.FilterPolicy
	_, err := d.Command(OpLESetScanParameters, cmd[:], nil)
	return err
}

// SetScanEnable starts or stops legacy BLE scanning via
// HCI_LE_Set_Scan_Enable. Received advertisements arrive as HCI Event packets
// via ReadPacket and can be decoded with ParseAdvReports.
func (d *Device) SetScanEnable(enable, filterDuplicates bool) error {
	var cmd [2]byte
	if enable {
		cmd[0] = 1
	}
	if filterDuplicates {
		cmd[1] = 1
	}
	_, err := d.Command(OpLESetScanEnable, cmd[:], nil)
	return err
}
