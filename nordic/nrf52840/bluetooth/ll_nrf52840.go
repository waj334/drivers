//go:build nrf52840

package bluetooth

import (
	"encoding/binary"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/rng"
	regRadio "pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/reg/radio"
)

const (
	maxHCIPacketSize = 264
	rxQueueCap       = 24
	dupCacheCap      = 32

	// BLE Advertising PDU types (lower 4 bits of S0 header).
	pduAdvInd        byte = 0x00
	pduAdvDirectInd  byte = 0x01
	pduAdvNonConnInd byte = 0x02
	pduScanReq       byte = 0x03
	pduScanRsp       byte = 0x04
	pduConnectInd    byte = 0x05
	pduAdvScanInd    byte = 0x06
	pduAdvExtInd     byte = 0x07 // Also AUX_ADV_IND / AUX_SYNC_IND on secondary channels
)

type hciFrame struct {
	typ  PacketType
	len  uint16
	data [maxHCIPacketSize]byte
}

type dupEntry struct {
	addr    [6]byte
	evtType uint8
	valid   bool
}

type connState struct {
	active        bool
	handle        uint16
	accessAddr    uint32
	crcInit       uint32
	winSizeUs     uint32
	winOffsetUs   uint32
	intervalUs    uint32
	latency       uint16
	timeoutUs     uint32
	chMap         [5]byte
	hop           uint8
	useCSA2       bool
	channelID     uint16
	eventCounter  uint16
	lastUnmapped  uint8
	peerAddr      [6]byte // LE wire order
	peerAddrType  AddrType
	phy           PHY
	sn            uint8
	nesn          uint8
	nextAnchorUs  uint32
	lastRxUs      uint32
	txACLData     [251]byte
	txACLLen      uint16
	txLLID        uint8
	txPending     bool
	termPending   bool
	termReason    uint8
}

// Device is an nRF52840 pure-Go BLE 5.4 Link Layer + H4 HCI controller.
type Device struct {
	cfg         Config
	initialized atomic.Bool
	closing     atomic.Bool
	loopDone    atomic.Bool

	cmdMu   sync.Mutex
	stateMu sync.Mutex

	publicAddr [6]byte // LE wire order (LSB at [0])
	randomAddr [6]byte // LE wire order (LSB at [0])

	// Legacy & Extended Advertising state.
	advEnabled     bool
	extAdvEnabled  bool
	perAdvEnabled  bool
	advParams      AdvertisingParams
	extParams      ExtendedAdvertisingParams
	advData        [MaxLegacyAdvDataLen]byte
	advDataLen     uint8
	scanRspData    [MaxLegacyAdvDataLen]byte
	scanRspDataLen uint8
	extAdvData     [MaxExtendedAdvDataLen]byte
	extAdvDataLen  uint8
	perAdvData     [MaxExtendedAdvDataLen]byte
	perAdvDataLen  uint8
	advDID         uint16

	// Scanning state.
	scanEnabled   bool
	scanFilterDup bool
	scanParams    ScanParams
	scanChannel   uint8
	dupCache      [dupCacheCap]dupEntry
	dupPos        uint8

	// Resolving List (hardware AAR privacy).
	resolvingIRKs [16][16]byte
	resolvingCnt  uint8
	addrResEnable bool

	// Active peripheral connection (handle 0x0001).
	conn connState

	// DMA radio packet buffers in Data RAM ([S0, Length, Payload...]).
	txRadioPkt  [260]byte
	rxRadioPkt  [260]byte
	auxRadioPkt [260]byte

	// H4 HCI Event / ACL RX queue + async packet callback.
	rxRing    [rxQueueCap]hciFrame
	rxHead    uint8
	rxCount   uint8
	onPacket  func(typ PacketType, data []byte)
}

// New creates an uninitialized BLE 5.4 controller with cfg.
func New(cfg Config) *Device {
	if cfg.PrimaryPHY == 0 {
		cfg.PrimaryPHY = PHY1M
	}
	if cfg.SecondaryPHY == 0 {
		cfg.SecondaryPHY = PHY2M
	}
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = 2 * time.Second
	}
	return &Device{cfg: cfg}
}

// NewDefault creates an uninitialized BLE 5.4 controller with DefaultConfig().
func NewDefault() *Device {
	return New(DefaultConfig())
}

// Init acquires NRF_RADIO, loads factory FICR addresses, and starts the
// background BLE 5.4 Link Layer scheduler goroutine.
func (d *Device) Init() error {
	if d.initialized.Load() {
		return ErrAlreadyInitialized
	}
	if err := radio.Acquire(radio.ProtoBLE); err != nil {
		return ErrRadioBusy
	}

	ficrAddr, _ := nrf52840.DeviceAddr()
	d.publicAddr = ficrAddr
	d.randomAddr = ficrAddr
	d.randomAddr[5] |= 0xC0 // Ensure Random Static bits 47:46 = 11b

	var zero [6]byte
	if d.cfg.RandomAddress != zero {
		for i := 0; i < 6; i++ {
			d.randomAddr[i] = d.cfg.RandomAddress[5-i]
		}
	}

	d.advParams = DefaultAdvertisingParams()
	d.scanParams = DefaultScanParams()
	d.scanChannel = 37
	d.closing.Store(false)
	d.loopDone.Store(false)
	d.initialized.Store(true)

	go runBLEWorker(d)
	return nil
}

// Close stops BLE activities and releases NRF_RADIO for other protocols.
func (d *Device) Close() error {
	if !d.initialized.Load() {
		return nil
	}
	d.closing.Store(true)
	deadline := nrf52840.Micros() + 250_000
	for !d.loopDone.Load() && int32(deadline-nrf52840.Micros()) > 0 {
		runtime.Gosched()
	}
	d.initialized.Store(false)
	radio.ConfigureCTE(0, 0, false)
	radio.Release(radio.ProtoBLE)
	return nil
}

// OnPacket registers an optional callback invoked whenever the controller emits
// an HCI Event or incoming ACL Data packet.
func (d *Device) OnPacket(fn func(typ PacketType, data []byte)) {
	d.stateMu.Lock()
	d.onPacket = fn
	d.stateMu.Unlock()
}

func (d *Device) enqueueHCI(typ PacketType, payload []byte) {
	state := cortexm.DisableInterrupts()
	if d.rxCount == rxQueueCap {
		d.rxHead = (d.rxHead + 1) % rxQueueCap
		d.rxCount--
	}
	idx := (d.rxHead + d.rxCount) % rxQueueCap
	slot := &d.rxRing[idx]
	slot.typ = typ
	n := copy(slot.data[:], payload)
	slot.len = uint16(n)
	d.rxCount++
	cb := d.onPacket
	cortexm.EnableInterrupts(state)

	if cb != nil {
		cb(typ, payload[:n])
	}
}

// ReadPacket reads the next HCI Event or ACL packet into buf (excluding the H4
// indicator byte). A zero or negative timeout polls without blocking.
func (d *Device) ReadPacket(buf []byte, timeout time.Duration) (PacketType, int, error) {
	if !d.initialized.Load() {
		return 0, 0, ErrNotInitialized
	}
	hasDeadline := timeout > 0
	var deadline time.Time
	if hasDeadline {
		deadline = time.Now().Add(timeout)
	}

	for {
		state := cortexm.DisableInterrupts()
		if d.rxCount > 0 {
			slot := &d.rxRing[d.rxHead]
			typ := slot.typ
			n := int(slot.len)
			if len(buf) < n {
				cortexm.EnableInterrupts(state)
				return typ, 0, ErrBufferTooSmall
			}
			d.rxHead = (d.rxHead + 1) % rxQueueCap
			d.rxCount--
			copy(buf[:n], slot.data[:n])
			cortexm.EnableInterrupts(state)
			return typ, n, nil
		}
		cortexm.EnableInterrupts(state)

		if !hasDeadline || !time.Now().Before(deadline) {
			return 0, 0, ErrTimeout
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// WritePacket processes an outgoing H4 HCI Command or ACL Data packet.
func (d *Device) WritePacket(typ PacketType, data []byte) error {
	if !d.initialized.Load() {
		return ErrNotInitialized
	}
	switch typ {
	case PacketCommand:
		if len(data) < 3 {
			return ErrBadPacket
		}
		opcode := binary.LittleEndian.Uint16(data[0:2])
		plen := int(data[2])
		if 3+plen > len(data) {
			return ErrBadPacket
		}
		var retBuf [72]byte
		retLen, emitStatus, status := d.execHCICommand(opcode, data[3:3+plen], retBuf[:])
		if emitStatus {
			var evt [6]byte
			evt[0] = EventCommandStatus
			evt[1] = 4
			evt[2] = status
			evt[3] = 1
			binary.LittleEndian.PutUint16(evt[4:6], opcode)
			d.enqueueHCI(PacketEvent, evt[:])
		} else {
			var evt [80]byte
			evt[0] = EventCommandComplete
			evt[1] = byte(3 + retLen)
			evt[2] = 1
			binary.LittleEndian.PutUint16(evt[3:5], opcode)
			copy(evt[5:5+retLen], retBuf[:retLen])
			d.enqueueHCI(PacketEvent, evt[:5+retLen])
		}
		return nil

	case PacketACL:
		// H4 ACL header: Handle+Flags (2B LE), DataTotalLen (2B LE), Payload (N).
		if len(data) < 4 {
			return ErrBadPacket
		}
		handleFlags := binary.LittleEndian.Uint16(data[0:2])
		handle := handleFlags & 0x0FFF
		pbFlag := (handleFlags >> 12) & 0x03
		dlen := int(binary.LittleEndian.Uint16(data[2:4]))
		if 4+dlen > len(data) || dlen > 251 {
			return ErrBufferTooSmall
		}
		d.stateMu.Lock()
		if !d.conn.active || d.conn.handle != handle {
			d.stateMu.Unlock()
			return ErrInvalidArg
		}
		copy(d.conn.txACLData[:dlen], data[4:4+dlen])
		d.conn.txACLLen = uint16(dlen)
		if pbFlag == 0x01 {
			d.conn.txLLID = 0x01 // Continuation L2CAP fragment
		} else {
			d.conn.txLLID = 0x02 // Start of L2CAP PDU
		}
		d.conn.txPending = true
		d.stateMu.Unlock()
		return nil

	default:
		return ErrInvalidArg
	}
}

// Command executes an HCI command synchronously and returns its return parameters
// (starting with the 1-byte HCI status code) in resp.
func (d *Device) Command(opcode uint16, params []byte, resp []byte) (int, error) {
	if !d.initialized.Load() {
		return 0, ErrNotInitialized
	}
	if len(params) > 255 {
		return 0, ErrBufferTooSmall
	}
	d.cmdMu.Lock()
	defer d.cmdMu.Unlock()

	var retBuf [72]byte
	retLen, _, status := d.execHCICommand(opcode, params, retBuf[:])
	copied := copy(resp, retBuf[:retLen])
	if status != 0 {
		return copied, &Error{Opcode: opcode, Status: status}
	}
	return copied, nil
}

func (d *Device) execHCICommand(opcode uint16, p []byte, out []byte) (retLen int, isStatus bool, status uint8) {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()

	out[0] = 0 // Success

	switch opcode {
	case OpReset:
		d.advEnabled = false
		d.extAdvEnabled = false
		d.perAdvEnabled = false
		d.scanEnabled = false
		d.conn = connState{}
		d.dupPos = 0
		for i := range d.dupCache {
			d.dupCache[i].valid = false
		}
		return 1, false, 0

	case OpSetEventMask, OpLESetEventMask:
		return 1, false, 0

	case OpReadLocalVersion:
		out[1] = CoreSpecVersion5_4 // HCI Version: Bluetooth Core Spec 5.4
		binary.LittleEndian.PutUint16(out[2:4], 0x0540)
		out[4] = CoreSpecVersion5_4 // LMP Version: Bluetooth Core Spec 5.4
		binary.LittleEndian.PutUint16(out[5:7], NordicCompanyID)
		binary.LittleEndian.PutUint16(out[7:9], 0x0540)
		return 9, false, 0

	case OpReadLocalSupportedFeatures:
		// Byte 4 bit 6 = LE Supported (Controller), bit 5 = BR/EDR Not Supported.
		for i := 1; i < 9; i++ {
			out[i] = 0
		}
		out[5] = (1 << 5) | (1 << 6)
		return 9, false, 0

	case OpReadBDAddr:
		copy(out[1:7], d.publicAddr[:])
		return 7, false, 0

	case OpLEReadBufferSize:
		binary.LittleEndian.PutUint16(out[1:3], 251) // HC_LE_ACL_Data_Packet_Length
		out[3] = 8                                   // HC_Total_Num_LE_ACL_Data_Packets
		return 4, false, 0

	case OpLEReadLocalSupportedFeatures:
		for i := 1; i < 9; i++ {
			out[i] = 0
		}
		// Bit 0: LE Encryption, Bit 5: Data Packet Length Extension, Bit 6: LL Privacy,
		// Bit 8: LE 2M PHY, Bit 11: LE Coded PHY, Bit 12: LE Extended Adv,
		// Bit 13: LE Periodic Adv, Bit 14: CSA #2, Bit 19: Connectionless CTE TX.
		feats := uint64(1<<0) | (1 << 5) | (1 << 6) | (1 << 8) | (1 << 11) | (1 << 12) | (1 << 13) | (1 << 14) | (1 << 19)
		binary.LittleEndian.PutUint64(out[1:9], feats)
		return 9, false, 0

	case OpLESetRandomAddress, OpLESetAdvertisingSetRandomAddress:
		off := 0
		if opcode == OpLESetAdvertisingSetRandomAddress {
			off = 1
		}
		if len(p) < off+6 {
			out[0] = 0x12 // Invalid HCI Command Parameters
			return 1, false, 0x12
		}
		copy(d.randomAddr[:], p[off:off+6])
		return 1, false, 0

	case OpLEReadAdvertisingChannelTxPower:
		out[1] = byte(d.cfg.TxPower)
		return 2, false, 0

	case OpLESetAdvertisingParameters:
		if len(p) < 15 {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.advParams.MinInterval = binary.LittleEndian.Uint16(p[0:2])
		d.advParams.MaxInterval = binary.LittleEndian.Uint16(p[2:4])
		d.advParams.Type = AdvType(p[4])
		d.advParams.OwnAddrType = AddrType(p[5])
		d.advParams.PeerAddrType = AddrType(p[6])
		for i := 0; i < 6; i++ {
			d.advParams.PeerAddr[i] = p[12-i]
		}
		d.advParams.ChannelMap = AdvChannelMap(p[13])
		if d.advParams.ChannelMap == 0 {
			d.advParams.ChannelMap = AdvChannelAll
		}
		d.advParams.FilterPolicy = p[14]
		return 1, false, 0

	case OpLESetAdvertisingData:
		if len(p) < 1 || int(p[0]) > MaxLegacyAdvDataLen || len(p) < 1+int(p[0]) {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.advDataLen = p[0]
		copy(d.advData[:d.advDataLen], p[1:1+d.advDataLen])
		return 1, false, 0

	case OpLESetScanResponseData:
		if len(p) < 1 || int(p[0]) > MaxLegacyAdvDataLen || len(p) < 1+int(p[0]) {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.scanRspDataLen = p[0]
		copy(d.scanRspData[:d.scanRspDataLen], p[1:1+d.scanRspDataLen])
		return 1, false, 0

	case OpLESetAdvertisingEnable:
		if len(p) < 1 {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.advEnabled = p[0] != 0
		if d.advEnabled {
			d.extAdvEnabled = false
		}
		return 1, false, 0

	case OpLESetScanParameters:
		if len(p) < 7 {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.scanParams.Type = ScanType(p[0])
		d.scanParams.Interval = binary.LittleEndian.Uint16(p[1:3])
		d.scanParams.Window = binary.LittleEndian.Uint16(p[3:5])
		d.scanParams.OwnAddrType = AddrType(p[5])
		d.scanParams.FilterPolicy = p[6]
		if d.scanParams.PHY == 0 {
			d.scanParams.PHY = PHY1M
		}
		return 1, false, 0

	case OpLESetScanEnable, OpLESetExtendedScanEnable:
		if len(p) < 2 {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.scanEnabled = p[0] != 0
		d.scanFilterDup = p[1] != 0
		if d.scanEnabled {
			for i := range d.dupCache {
				d.dupCache[i].valid = false
			}
		}
		return 1, false, 0

	case OpLERand:
		_, _ = rng.RNG.Read(out[1:9])
		return 9, false, 0

	case OpLEEncrypt:
		if len(p) < 32 {
			out[0] = 0x12
			return 1, false, 0x12
		}
		var keyBE, ptBE [16]byte
		for i := 0; i < 16; i++ {
			keyBE[i] = p[15-i]
			ptBE[i] = p[31-i]
		}
		ctBE, err := crypto.EncryptBlock(keyBE, ptBE)
		if err != nil {
			out[0] = 0x1F
			return 1, false, 0x1F
		}
		for i := 0; i < 16; i++ {
			out[1+i] = ctBE[15-i]
		}
		return 17, false, 0

	case OpLEAddDeviceToResolvingList:
		if len(p) < 39 || d.resolvingCnt >= 16 {
			out[0] = 0x07 // Memory Capacity Exceeded
			return 1, false, 0x07
		}
		copy(d.resolvingIRKs[d.resolvingCnt][:], p[7:23]) // Peer_IRK
		d.resolvingCnt++
		return 1, false, 0

	case OpLEClearResolvingList:
		d.resolvingCnt = 0
		return 1, false, 0

	case OpLEReadResolvingListSize:
		out[1] = 16
		return 2, false, 0

	case OpLESetAddressResolutionEnable:
		if len(p) < 1 {
			out[0] = 0x12
			return 1, false, 0x12
		}
		d.addrResEnable = p[0] != 0
		return 1, false, 0

	case OpLESetDefaultPHY:
		if len(p) >= 3 {
			if p[1]&0x02 != 0 {
				d.cfg.SecondaryPHY = PHY2M
			} else if p[1]&0x04 != 0 {
				d.cfg.SecondaryPHY = PHYCodedS8
			} else if p[1]&0x01 != 0 {
				d.cfg.SecondaryPHY = PHY1M
			}
		}
		return 1, false, 0

	case OpDisconnect:
		if len(p) < 3 {
			return 1, true, 0x12
		}
		handle := binary.LittleEndian.Uint16(p[0:2])
		if !d.conn.active || d.conn.handle != handle {
			return 1, true, 0x02 // Unknown Connection Identifier
		}
		d.conn.termReason = p[2]
		d.conn.termPending = true
		return 1, true, 0

	default:
		// Unknown opcode -> Unknown HCI Command (0x01)
		out[0] = 0x01
		return 1, false, 0x01
	}
}

// Reset sends an HCI_Reset command to the BLE controller.
func (d *Device) Reset() error {
	_, err := d.Command(OpReset, nil, nil)
	return err
}

// Address returns the controller's Bluetooth Device Address (MSB first).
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

// SetRandomAddress sets the LE Random Device Address (MSB first).
func (d *Device) SetRandomAddress(addr [6]byte) error {
	var p [6]byte
	for i := 0; i < 6; i++ {
		p[i] = addr[5-i]
	}
	_, err := d.Command(OpLESetRandomAddress, p[:], nil)
	return err
}

// LocalVersion reads the controller's BLE 5.4 HCI/LMP version information.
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

// SetAdvertisingParams configures legacy BLE advertising parameters.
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

// SetAdvertisingData sets up to 31 bytes of legacy BLE advertising payload.
func (d *Device) SetAdvertisingData(ad []byte) error {
	if len(ad) > MaxLegacyAdvDataLen {
		return ErrBufferTooSmall
	}
	var cmd [32]byte
	cmd[0] = byte(len(ad))
	copy(cmd[1:], ad)
	_, err := d.Command(OpLESetAdvertisingData, cmd[:], nil)
	return err
}

// SetScanResponseData sets up to 31 bytes of legacy BLE scan response payload.
func (d *Device) SetScanResponseData(ad []byte) error {
	if len(ad) > MaxLegacyAdvDataLen {
		return ErrBufferTooSmall
	}
	var cmd [32]byte
	cmd[0] = byte(len(ad))
	copy(cmd[1:], ad)
	_, err := d.Command(OpLESetScanResponseData, cmd[:], nil)
	return err
}

// SetAdvertisingEnable starts or stops legacy BLE advertising.
func (d *Device) SetAdvertisingEnable(enable bool) error {
	var cmd [1]byte
	if enable {
		cmd[0] = 1
	}
	_, err := d.Command(OpLESetAdvertisingEnable, cmd[:], nil)
	return err
}

// StartAdvertisingName configures and starts legacy BLE undirected advertising
// broadcasting name with LE General Discoverable | BR/EDR Not Supported flags.
func (d *Device) StartAdvertisingName(name string) error {
	if err := d.SetAdvertisingParams(DefaultAdvertisingParams()); err != nil {
		return err
	}
	ad := BuildAdvData(ADFlagLEGeneralDiscoverable|ADFlagBREDRNotSupported, name)
	if err := d.SetAdvertisingData(ad); err != nil {
		return err
	}
	if err := d.SetScanResponseData(BuildAdvData(0, name)); err != nil {
		return err
	}
	return d.SetAdvertisingEnable(true)
}

// ConfigureExtendedAdvertising configures BLE 5.0-5.4 Extended Advertising
// (ADV_EXT_IND on PrimaryPHY + AUX_ADV_IND on SecondaryPHY, up to 240 bytes AD
// plus optional BLE 5.1-5.4 Direction Finding CTE).
func (d *Device) ConfigureExtendedAdvertising(p ExtendedAdvertisingParams, data []byte) error {
	if !d.initialized.Load() {
		return ErrNotInitialized
	}
	if len(data) > MaxExtendedAdvDataLen {
		return ErrBufferTooSmall
	}
	if p.Interval == 0 {
		p.Interval = 0x00A0
	}
	if p.PrimaryPHY != PHYCodedS8 {
		p.PrimaryPHY = PHY1M
	}
	if p.SecondaryPHY == 0 {
		p.SecondaryPHY = PHY2M
	}
	if p.AuxDataChannel > 36 {
		p.AuxDataChannel = 9
	}

	d.stateMu.Lock()
	d.extParams = p
	d.extAdvDataLen = uint8(len(data))
	copy(d.extAdvData[:len(data)], data)
	d.advDID = (d.advDID + 1) & 0x0FFF
	d.stateMu.Unlock()
	return nil
}

// SetExtendedAdvertisingEnable starts or stops BLE 5.0-5.4 Extended Advertising.
func (d *Device) SetExtendedAdvertisingEnable(enable bool) error {
	if !d.initialized.Load() {
		return ErrNotInitialized
	}
	d.stateMu.Lock()
	d.extAdvEnabled = enable
	if enable {
		d.advEnabled = false
	}
	d.stateMu.Unlock()
	return nil
}

// SetPeriodicAdvertising configures and enables/disables BLE 5.0-5.4 Periodic
// Advertising (AUX_SYNC_IND) accompanying an extended advertising set.
func (d *Device) SetPeriodicAdvertising(enable bool, data []byte) error {
	if !d.initialized.Load() {
		return ErrNotInitialized
	}
	if len(data) > MaxExtendedAdvDataLen {
		return ErrBufferTooSmall
	}
	d.stateMu.Lock()
	d.perAdvDataLen = uint8(len(data))
	copy(d.perAdvData[:len(data)], data)
	d.perAdvEnabled = enable
	d.stateMu.Unlock()
	return nil
}

// SetScanParams configures BLE scan timing and PHY (PHY1M, PHY2M, or PHYCodedS8).
func (d *Device) SetScanParams(p ScanParams) error {
	if p.PHY == 0 {
		p.PHY = PHY1M
	}
	d.stateMu.Lock()
	d.scanParams.PHY = p.PHY
	d.stateMu.Unlock()

	if p.Interval == 0 {
		p.Interval = 0x0060
	}
	if p.Window == 0 || p.Window > p.Interval {
		p.Window = p.Interval / 2
		if p.Window < 4 {
			p.Window = 4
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

// SetScanEnable starts or stops BLE scanning.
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

// ---------------------------------------------------------------------------
// Hardware NRF_RADIO BLE 5.4 Link Layer Engine
// ---------------------------------------------------------------------------

func txPowerReg(tp TxPower) uint32 {
	switch {
	case tp >= 8:
		return uint32(radio.TxPowerPos8dBm)
	case tp >= 6:
		return uint32(radio.TxPowerPos6dBm)
	case tp >= 4:
		return uint32(radio.TxPowerPos4dBm)
	case tp >= 2:
		return uint32(radio.TxPowerPos2dBm)
	case tp >= 0:
		return uint32(radio.TxPower0dBm)
	case tp >= -4:
		return uint32(radio.TxPowerNeg4dBm)
	case tp >= -8:
		return uint32(radio.TxPowerNeg8dBm)
	case tp >= -12:
		return uint32(radio.TxPowerNeg12dBm)
	case tp >= -16:
		return uint32(radio.TxPowerNeg16dBm)
	case tp >= -20:
		return uint32(radio.TxPowerNeg20dBm)
	default:
		return uint32(radio.TxPowerNeg40dBm)
	}
}

func (d *Device) configureBLERadio(phy PHY, ch uint8, accessAddr uint32, crcInit uint32) {
	radio.Disable()
	hw := regRadio.Radio
	radio.SetFastRampUp(true)
	hw.Txpower.Store(txPowerReg(d.cfg.TxPower))

	var pcnf0 uint32
	switch phy {
	case PHY2M:
		hw.Mode.Store(uint32(radio.ModeBle2Mbit))
		// LFLEN=8, S0LEN=1, S1LEN=0, PLEN=16bit (1 << 24)
		pcnf0 = 8 | (1 << 8) | (1 << 24)
	case PHYCodedS8:
		hw.Mode.Store(uint32(radio.ModeBleLR125Kbit))
		// LFLEN=8, S0LEN=1, S1LEN=0, CILEN=2 (bits 19:18), PLEN=LongRange (2 << 24), TERMLEN=3 (bits 30:29)
		pcnf0 = 8 | (1 << 8) | (2 << 18) | (2 << 24) | (3 << 29)
	case PHYCodedS2:
		hw.Mode.Store(uint32(radio.ModeBleLR500Kbit))
		pcnf0 = 8 | (1 << 8) | (2 << 18) | (2 << 24) | (3 << 29)
	default: // PHY1M
		hw.Mode.Store(uint32(radio.ModeBle1Mbit))
		// LFLEN=8, S0LEN=1, S1LEN=0, PLEN=8bit (0 << 24)
		pcnf0 = 8 | (1 << 8)
	}
	hw.Pcnf0.Store(pcnf0)

	// PCNF1: MAXLEN=255, STATLEN=0, BALEN=3 (bits 18:16), ENDIAN=Little (0), WHITEEN=1 (bit 25).
	hw.Pcnf1.Store(255 | (3 << 16) | (1 << 25))

	// Split 32-bit BLE Access Address across BASE0 (bits 31:8 = LSB 3 bytes) and PREFIX0.AP0 (MSB byte).
	hw.Base0.Store((accessAddr & 0x00FF_FFFF) << 8)
	hw.Prefix0.Store((accessAddr >> 24) & 0xFF)
	hw.Txaddress.Store(0)
	hw.Rxaddresses.Store(1) // Logical address 0

	// 24-bit BLE CRC skipping Access Address.
	hw.Crccnf.Store(3 | (1 << 8))
	hw.Crcpoly.Store(0x00065B)
	hw.Crcinit.Store(crcInit & 0x00FF_FFFF)

	_ = radio.SetFrequencyMHz(ChannelFrequencyMHz(ch))
	hw.Datawhiteiv.Store(uint32(ch) & 0x3F)
	hw.Tifs.Store(150)
}

func (d *Device) ownAddressLocked(ownType AddrType) (addr [6]byte, txAddRandom bool) {
	if ownType == AddrRandom || ownType == AddrRPAOrRandom {
		return d.randomAddr, true
	}
	return d.publicAddr, false
}

// runBLEWorker time-slices BLE legacy/extended advertising, active/passive
// scanning, and active peripheral connection events on NRF_RADIO.
//
//sigo:stacksize 8192
func runBLEWorker(d *Device) {
	defer d.loopDone.Store(true)

	nextAdvUs := nrf52840.Micros()
	for !d.closing.Load() {
		nowUs := nrf52840.Micros()

		d.stateMu.Lock()
		connActive := d.conn.active
		advOn := d.advEnabled
		extAdvOn := d.extAdvEnabled
		scanOn := d.scanEnabled
		d.stateMu.Unlock()

		// 1. Service active BLE connection event when approaching anchor point.
		if connActive {
			d.serviceConnectionEvent()
		}

		// 2. Service Legacy or Extended Advertising event when due.
		if (advOn || extAdvOn) && int32(nowUs-nextAdvUs) >= 0 {
			intervalUnits := uint32(0x00A0)
			if extAdvOn {
				d.stepExtendedAdvertising()
				if d.extParams.Interval > 0 {
					intervalUnits = uint32(d.extParams.Interval)
				}
			} else {
				d.stepLegacyAdvertising()
				if d.advParams.MinInterval > 0 {
					intervalUnits = uint32(d.advParams.MinInterval)
				}
			}
			// Add 0..7 ms pseudo-random advDelay per Bluetooth Core Spec Vol 6 Part B §4.4.2.2.
			jitterUs := (rng.RNG.Uint32() & 0x1FFF)
			nextAdvUs = nrf52840.Micros() + intervalUnits*625 + jitterUs
		}

		// 3. Service BLE Scanning slice.
		if scanOn {
			d.stepScanSlice(12_000) // 12 ms listen slice per primary channel
		} else if !connActive {
			time.Sleep(5 * time.Millisecond)
		} else {
			time.Sleep(time.Millisecond)
		}
	}
}

func (d *Device) stepLegacyAdvertising() {
	d.stateMu.Lock()
	if !d.advEnabled {
		d.stateMu.Unlock()
		return
	}
	params := d.advParams
	ownAddr, txAdd := d.ownAddressLocked(params.OwnAddrType)
	var ad [MaxLegacyAdvDataLen]byte
	adLen := int(d.advDataLen)
	copy(ad[:adLen], d.advData[:adLen])
	var rsp [MaxLegacyAdvDataLen]byte
	rspLen := int(d.scanRspDataLen)
	copy(rsp[:rspLen], d.scanRspData[:rspLen])
	d.stateMu.Unlock()

	var pduType byte
	scannable := false
	connectable := false
	switch params.Type {
	case AdvNonConnInd:
		pduType = pduAdvNonConnInd
	case AdvScanInd:
		pduType = pduAdvScanInd
		scannable = true
	case AdvDirectIndHighDuty, AdvDirectIndLowDuty:
		pduType = pduAdvDirectInd
		connectable = true
	default: // AdvInd
		pduType = pduAdvInd
		scannable = true
		connectable = true
	}

	s0 := pduType | (1 << 5) // ChSel=1 (CSA #2 supported!)
	if txAdd {
		s0 |= 1 << 6 // TxAdd
	}
	if pduType == pduAdvDirectInd && params.PeerAddrType != AddrPublic {
		s0 |= 1 << 7 // RxAdd
	}

	d.txRadioPkt[0] = s0
	if pduType == pduAdvDirectInd {
		d.txRadioPkt[1] = 12
		copy(d.txRadioPkt[2:8], ownAddr[:])
		for i := 0; i < 6; i++ {
			d.txRadioPkt[8+i] = params.PeerAddr[5-i]
		}
	} else {
		d.txRadioPkt[1] = byte(6 + adLen)
		copy(d.txRadioPkt[2:8], ownAddr[:])
		copy(d.txRadioPkt[8:8+adLen], ad[:adLen])
	}

	channels := [3]uint8{37, 38, 39}
	masks := [3]AdvChannelMap{AdvChannel37, AdvChannel38, AdvChannel39}

	for i, ch := range channels {
		if params.ChannelMap&masks[i] == 0 {
			continue
		}
		d.configureBLERadio(PHY1M, ch, AdvAccessAddress, AdvCRCInit)

		if !scannable && !connectable {
			_ = radio.TransmitPacket(unsafe.Pointer(&d.txRadioPkt[0]), 2_000)
			continue
		}

		// Connectable/Scannable: TX ADV_IND then auto-turnaround to RX within 150 us T_IFS
		// to catch SCAN_REQ or CONNECT_IND!
		if d.txAdvAndListenReq(&ownAddr, txAdd, rsp[:rspLen], scannable, connectable) {
			// Connection established on CONNECT_IND!
			return
		}
	}
}

func (d *Device) txAdvAndListenReq(ownAddr *[6]byte, txAdd bool, scanRsp []byte, scannable, connectable bool) (connected bool) {
	hw := regRadio.Radio
	hw.Packetptr.Store(uint32(uintptr(unsafe.Pointer(&d.txRadioPkt[0]))))
	hw.Eventsready.Store(0)
	hw.Eventsend.Store(0)
	hw.Eventsdisabled.Store(0)
	// TX -> END_DISABLE -> DISABLED_RXEN -> READY_START -> END_DISABLE (150 us T_IFS).
	hw.Shorts.Store((1 << 0) | (1 << 1) | (1 << 3)) // READY_START | END_DISABLE | DISABLED_RXEN
	cortexm.DSB()
	hw.Taskstxen.Store(1)

	// Wait for TX phase DISABLED.
	start := nrf52840.Micros()
	for hw.Eventsdisabled.Load() == 0 {
		if nrf52840.Micros()-start > 2_500 {
			radio.Disable()
			return false
		}
	}
	hw.Eventsdisabled.Store(0)
	// Switch PACKETPTR to rxRadioPkt while radio is ramping up RX (~40 us) and
	// clear DISABLED_RXEN so RX ends in DISABLED!
	hw.Packetptr.Store(uint32(uintptr(unsafe.Pointer(&d.rxRadioPkt[0]))))
	hw.Eventsaddress.Store(0)
	hw.Eventsend.Store(0)
	hw.Shorts.Store((1 << 0) | (1 << 1)) // READY_START | END_DISABLE

	// Wait up to 450 us for incoming SCAN_REQ or CONNECT_IND preamble/address.
	rxWait := nrf52840.Micros()
	for hw.Eventsaddress.Load() == 0 {
		if nrf52840.Micros()-rxWait > 420 {
			radio.Disable()
			return false
		}
	}
	// Address matched; wait for packet END + DISABLED.
	for hw.Eventsdisabled.Load() == 0 {
		if nrf52840.Micros()-rxWait > 1_500 {
			radio.Disable()
			return false
		}
	}
	hw.Eventsdisabled.Store(0)
	if (hw.Crcstatus.Load() & 1) == 0 {
		return false
	}

	rxType := d.rxRadioPkt[0] & 0x0F
	rxLen := int(d.rxRadioPkt[1])

	// Handle SCAN_REQ: [ScanA(6), AdvA(6)] == 12 bytes.
	if scannable && rxType == pduScanReq && rxLen == 12 && equalAddr6(d.rxRadioPkt[8:14], ownAddr[:]) {
		// Transmit SCAN_RSP after T_IFS.
		rspHdr := pduScanRsp
		if txAdd {
			rspHdr |= 1 << 6
		}
		d.auxRadioPkt[0] = rspHdr
		d.auxRadioPkt[1] = byte(6 + len(scanRsp))
		copy(d.auxRadioPkt[2:8], ownAddr[:])
		copy(d.auxRadioPkt[8:8+len(scanRsp)], scanRsp)
		_ = radio.TransmitPacket(unsafe.Pointer(&d.auxRadioPkt[0]), 1_500)
		return false
	}

	// Handle CONNECT_IND: [InitA(6), AdvA(6), LLData(22)] == 34 bytes.
	if connectable && rxType == pduConnectInd && rxLen == 34 && equalAddr6(d.rxRadioPkt[8:14], ownAddr[:]) {
		rxEndUs := nrf52840.Micros()
		d.acceptConnection(d.rxRadioPkt[:2+34], rxEndUs)
		return true
	}
	return false
}

func equalAddr6(a, b []byte) bool {
	return len(a) >= 6 && len(b) >= 6 &&
		a[0] == b[0] && a[1] == b[1] && a[2] == b[2] &&
		a[3] == b[3] && a[4] == b[4] && a[5] == b[5]
}

func (d *Device) acceptConnection(pdu []byte, connectEndUs uint32) {
	llData := pdu[14:36]
	aa := binary.LittleEndian.Uint32(llData[0:4])
	crcInit := uint32(llData[4]) | uint32(llData[5])<<8 | uint32(llData[6])<<16
	winSize := uint32(llData[7]) * 1250
	winOffset := uint32(binary.LittleEndian.Uint16(llData[8:10])) * 1250
	interval := uint32(binary.LittleEndian.Uint16(llData[10:12])) * 1250
	latency := binary.LittleEndian.Uint16(llData[12:14])
	supTimeout := uint32(binary.LittleEndian.Uint16(llData[14:16])) * 10_000
	if supTimeout < interval*6 {
		supTimeout = interval * 6
	}

	var chMap [5]byte
	copy(chMap[:], llData[16:21])
	chMap[4] &= 0x1F
	hop := llData[21] & 0x1F
	useCSA2 := (pdu[0] & (1 << 5)) != 0
	peerRandom := (pdu[0] & (1 << 6)) != 0
	peerType := AddrPublic
	if peerRandom {
		peerType = AddrRandom
	}

	d.stateMu.Lock()
	d.advEnabled = false
	var peer [6]byte
	copy(peer[:], pdu[2:8])
	d.conn = connState{
		active:       true,
		handle:       0x0001,
		accessAddr:   aa,
		crcInit:      crcInit,
		winSizeUs:    winSize,
		winOffsetUs:  winOffset,
		intervalUs:   interval,
		latency:      latency,
		timeoutUs:    supTimeout,
		chMap:        chMap,
		hop:          hop,
		useCSA2:      useCSA2,
		channelID:    uint16(aa>>16) ^ uint16(aa&0xFFFF),
		eventCounter: 0,
		peerAddr:     peer,
		peerAddrType: peerType,
		phy:          PHY1M,
		nextAnchorUs: connectEndUs + 1250 + winOffset,
		lastRxUs:     connectEndUs,
	}
	d.stateMu.Unlock()

	// Emit HCI LE Connection Complete subevent (0x3E / 0x01).
	var evt [21]byte
	evt[0] = EventLEMeta
	evt[1] = 19
	evt[2] = LESubeventConnectionComplete
	evt[3] = 0x00 // Status: Success
	binary.LittleEndian.PutUint16(evt[4:6], 0x0001)
	evt[6] = 0x01 // Role: Peripheral (Slave)
	evt[7] = byte(peerType)
	copy(evt[8:14], peer[:])
	binary.LittleEndian.PutUint16(evt[14:16], uint16(interval/1250))
	binary.LittleEndian.PutUint16(evt[16:18], latency)
	binary.LittleEndian.PutUint16(evt[18:20], uint16(supTimeout/10_000))
	evt[20] = 0x00
	d.enqueueHCI(PacketEvent, evt[:])
}

func (d *Device) serviceConnectionEvent() {
	d.stateMu.Lock()
	if !d.conn.active {
		d.stateMu.Unlock()
		return
	}
	now := nrf52840.Micros()
	if int32(now-d.conn.lastRxUs) > int32(d.conn.timeoutUs) {
		handle := d.conn.handle
		d.conn = connState{}
		d.stateMu.Unlock()
		d.emitDisconnectComplete(handle, 0x08) // Connection Timeout
		return
	}
	// Listen 600 us before expected anchor window.
	if int32(d.conn.nextAnchorUs-now) > 2_000 {
		d.stateMu.Unlock()
		return
	}

	var ch uint8
	if d.conn.useCSA2 {
		ch = CSA2Channel(d.conn.eventCounter, d.conn.channelID, d.conn.chMap)
	} else {
		unmapped := (d.conn.lastUnmapped + d.conn.hop) % 37
		d.conn.lastUnmapped = unmapped
		if d.conn.chMap[unmapped>>3]&(1<<(unmapped&7)) != 0 {
			ch = unmapped
		} else {
			var remap [37]uint8
			cnt := uint8(0)
			for i := uint8(0); i < 37; i++ {
				if d.conn.chMap[i>>3]&(1<<(i&7)) != 0 {
					remap[cnt] = i
					cnt++
				}
			}
			if cnt > 0 {
				ch = remap[unmapped%cnt]
			}
		}
	}
	aa := d.conn.accessAddr
	crc := d.conn.crcInit
	phy := d.conn.phy
	winWaitUs := d.conn.winSizeUs + 3_000
	if winWaitUs < 4_500 {
		winWaitUs = 4_500
	}
	d.stateMu.Unlock()

	d.configureBLERadio(phy, ch, aa, crc)
	_, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxRadioPkt[0]), winWaitUs)

	d.stateMu.Lock()
	if !d.conn.active {
		d.stateMu.Unlock()
		return
	}
	d.conn.eventCounter++
	d.conn.nextAnchorUs += d.conn.intervalUs

	if err != nil || !crcOK {
		d.stateMu.Unlock()
		return
	}
	d.conn.lastRxUs = nrf52840.Micros()

	rxHdr := d.rxRadioPkt[0]
	rxLen := int(d.rxRadioPkt[1])
	rxLLID := rxHdr & 0x03
	rxSN := (rxHdr >> 3) & 1

	var aclDeliver []byte
	terminated := false
	termReason := uint8(0x13)

	if rxSN == d.conn.nesn {
		d.conn.nesn ^= 1
		if rxLLID == 0x03 && rxLen >= 1 {
			// LL Control PDU
			ctrlOp := d.rxRadioPkt[2]
			switch ctrlOp {
			case 0x02: // LL_TERMINATE_IND
				if rxLen >= 2 {
					termReason = d.rxRadioPkt[3]
				}
				terminated = true
			case 0x08, 0x0E: // LL_FEATURE_REQ / LL_SLAVE_FEATURE_REQ -> LL_FEATURE_RSP (0x09)
				d.conn.txLLID = 0x03
				d.conn.txACLData[0] = 0x09
				binary.LittleEndian.PutUint64(d.conn.txACLData[1:9], (1<<5)|(1<<8)|(1<<11)|(1<<14))
				d.conn.txACLLen = 9
				d.conn.txPending = true
			case 0x0C: // LL_VERSION_IND -> reply LL_VERSION_IND (BLE 5.4, Nordic 0x0059)
				if !d.conn.txPending {
					d.conn.txLLID = 0x03
					d.conn.txACLData[0] = 0x0C
					d.conn.txACLData[1] = CoreSpecVersion5_4
					binary.LittleEndian.PutUint16(d.conn.txACLData[2:4], NordicCompanyID)
					binary.LittleEndian.PutUint16(d.conn.txACLData[4:6], 0x0540)
					d.conn.txACLLen = 6
					d.conn.txPending = true
				}
			case 0x14: // LL_LENGTH_REQ -> LL_LENGTH_RSP (0x15)
				d.conn.txLLID = 0x03
				d.conn.txACLData[0] = 0x15
				binary.LittleEndian.PutUint16(d.conn.txACLData[1:3], 251)
				binary.LittleEndian.PutUint16(d.conn.txACLData[3:5], 2120)
				binary.LittleEndian.PutUint16(d.conn.txACLData[5:7], 251)
				binary.LittleEndian.PutUint16(d.conn.txACLData[7:9], 2120)
				d.conn.txACLLen = 9
				d.conn.txPending = true
			}
		} else if (rxLLID == 0x01 || rxLLID == 0x02) && rxLen > 0 {
			var hciACL [256]byte
			pb := uint16(0x02) // First automatically-flushable
			if rxLLID == 0x01 {
				pb = 0x01
			}
			binary.LittleEndian.PutUint16(hciACL[0:2], d.conn.handle|(pb<<12))
			binary.LittleEndian.PutUint16(hciACL[2:4], uint16(rxLen))
			copy(hciACL[4:4+rxLen], d.rxRadioPkt[2:2+rxLen])
			aclDeliver = hciACL[:4+rxLen]
		}
	}

	// Build peripheral response Data PDU.
	txHdr := byte(0x01) // Empty Data PDU (LLID=01, Len=0)
	txLen := 0
	sentHostACL := false
	if d.conn.termPending {
		txHdr = 0x03
		d.txRadioPkt[2] = 0x02 // LL_TERMINATE_IND
		d.txRadioPkt[3] = d.conn.termReason
		txLen = 2
		terminated = true
		termReason = 0x16 // Local Host Terminated
		d.conn.termPending = false
	} else if d.conn.txPending {
		txHdr = d.conn.txLLID & 0x03
		txLen = int(d.conn.txACLLen)
		copy(d.txRadioPkt[2:2+txLen], d.conn.txACLData[:txLen])
		sentHostACL = d.conn.txLLID != 0x03
		d.conn.txPending = false
		d.conn.sn ^= 1
	}
	txHdr |= (d.conn.nesn & 1) << 2
	txHdr |= (d.conn.sn & 1) << 3
	d.txRadioPkt[0] = txHdr
	d.txRadioPkt[1] = byte(txLen)
	handle := d.conn.handle
	if terminated {
		d.conn = connState{}
	}
	d.stateMu.Unlock()

	_ = radio.TransmitPacket(unsafe.Pointer(&d.txRadioPkt[0]), 2_000)

	if len(aclDeliver) > 0 {
		d.enqueueHCI(PacketACL, aclDeliver)
	}
	if sentHostACL {
		// Emit HCI Number Of Completed Packets (0x13).
		var ncp [7]byte
		ncp[0] = EventNumberOfCompletedPkts
		ncp[1] = 5
		ncp[2] = 1
		binary.LittleEndian.PutUint16(ncp[3:5], handle)
		binary.LittleEndian.PutUint16(ncp[5:7], 1)
		d.enqueueHCI(PacketEvent, ncp[:])
	}
	if terminated {
		d.emitDisconnectComplete(handle, termReason)
	}
}

func (d *Device) emitDisconnectComplete(handle uint16, reason uint8) {
	var evt [6]byte
	evt[0] = EventDisconnectionComplete
	evt[1] = 4
	evt[2] = 0x00 // Status: Success
	binary.LittleEndian.PutUint16(evt[3:5], handle)
	evt[5] = reason
	d.enqueueHCI(PacketEvent, evt[:])
}

// stepExtendedAdvertising transmits BLE 5.0-5.4 ADV_EXT_IND on primary channels
// 37, 38, 39 with an AuxPtr pointing to AUX_ADV_IND on the secondary PHY
// (PHY1M, PHY2M, PHYCodedS8, or PHYCodedS2) carrying up to 240 AD bytes + CTE.
func (d *Device) stepExtendedAdvertising() {
	d.stateMu.Lock()
	if !d.extAdvEnabled {
		d.stateMu.Unlock()
		return
	}
	ep := d.extParams
	ownAddr, txAdd := d.ownAddressLocked(ep.OwnAddrType)
	var data [MaxExtendedAdvDataLen]byte
	dLen := int(d.extAdvDataLen)
	copy(data[:dLen], d.extAdvData[:dLen])
	did := d.advDID
	perOn := d.perAdvEnabled
	var perData [MaxExtendedAdvDataLen]byte
	perLen := int(d.perAdvDataLen)
	if perOn {
		copy(perData[:perLen], d.perAdvData[:perLen])
	}
	d.stateMu.Unlock()

	const auxOffsetUs = 1200

	// Format ADV_EXT_IND Common Extended Advertising Payload:
	// ExtHdrLen(6 bits) | AdvMode(2 bits), ExtHdrFlags(1B): ADI(bit 3) | AuxPtr(bit 4) = 0x18,
	// ADI(2B), AuxPtr(3B). Total payload = 1 + 1 + 2 + 3 = 7 bytes.
	advMode := byte(0)
	if ep.Connectable {
		advMode = 0x01
	}
	auxPtr := EncodeAuxPtr(ep.AuxDataChannel, auxOffsetUs, ep.SecondaryPHY)
	adi := (did & 0x0FFF) | (uint16(ep.SID&0x0F) << 12)

	d.txRadioPkt[0] = pduAdvExtInd
	d.txRadioPkt[1] = 7
	d.txRadioPkt[2] = 6 | (advMode << 6) // ExtHdrLen=6
	d.txRadioPkt[3] = (1 << 3) | (1 << 4)
	binary.LittleEndian.PutUint16(d.txRadioPkt[4:6], adi)
	copy(d.txRadioPkt[6:9], auxPtr[:])

	// Format AUX_ADV_IND on SecondaryPHY:
	// ExtHdrFlags: AdvA(bit 0) | ADI(bit 3) = 0x09 (ExtHdrLen = 1 + 6 + 2 = 9 bytes).
	s0Aux := pduAdvExtInd
	if txAdd {
		s0Aux |= 1 << 6
	}
	extFlags := byte((1 << 0) | (1 << 3))
	hdrPos := 4
	copy(d.auxRadioPkt[hdrPos:hdrPos+6], ownAddr[:])
	hdrPos += 6
	binary.LittleEndian.PutUint16(d.auxRadioPkt[hdrPos:hdrPos+2], adi)
	hdrPos += 2
	if ep.CTEMode != CTEDisabled {
		// BLE 5.1-5.4 CTEInfo flag (bit 5) = 1 byte CTEInfo field.
		extFlags |= 1 << 5
		cteDur := ep.CTELength8us
		if cteDur < 2 {
			cteDur = 2
		}
		d.auxRadioPkt[hdrPos] = (cteDur & 0x1F) | (byte(ep.CTEMode-1) << 6)
		hdrPos++
	}
	extHdrLen := hdrPos - 3
	d.auxRadioPkt[0] = s0Aux
	d.auxRadioPkt[1] = byte(1 + extHdrLen + dLen)
	d.auxRadioPkt[2] = byte(extHdrLen) | (advMode << 6)
	d.auxRadioPkt[3] = extFlags
	copy(d.auxRadioPkt[hdrPos:hdrPos+dLen], data[:dLen])

	for _, priCh := range [3]uint8{37, 38, 39} {
		radio.ConfigureCTE(0, 0, false)
		d.configureBLERadio(ep.PrimaryPHY, priCh, AdvAccessAddress, AdvCRCInit)
		tStart := nrf52840.Micros()
		_ = radio.TransmitPacket(unsafe.Pointer(&d.txRadioPkt[0]), 4_000)

		// Wait until auxOffsetUs to transmit AUX_ADV_IND on ep.AuxDataChannel.
		if ep.CTEMode != CTEDisabled {
			radio.ConfigureCTE(uint8(ep.CTEMode)+1, ep.CTELength8us, false)
		}
		d.configureBLERadio(ep.SecondaryPHY, ep.AuxDataChannel, AdvAccessAddress, AdvCRCInit)
		for int32(tStart+auxOffsetUs-nrf52840.Micros()) > 45 {
		}
		_ = radio.TransmitPacket(unsafe.Pointer(&d.auxRadioPkt[0]), 6_000)
	}
	radio.ConfigureCTE(0, 0, false)

	// Optional BLE 5.0-5.4 Periodic Advertising AUX_SYNC_IND frame.
	if perOn {
		d.auxRadioPkt[0] = pduAdvExtInd
		d.auxRadioPkt[1] = byte(1 + perLen)
		d.auxRadioPkt[2] = 0 // ExtHdrLen=0, non-connectable/non-scannable
		copy(d.auxRadioPkt[3:3+perLen], perData[:perLen])
		syncCh := (ep.AuxDataChannel + 7) % 37
		d.configureBLERadio(ep.SecondaryPHY, syncCh, AdvAccessAddress, AdvCRCInit)
		_ = radio.TransmitPacket(unsafe.Pointer(&d.auxRadioPkt[0]), 6_000)
	}
}

func (d *Device) stepScanSlice(sliceUs uint32) {
	d.stateMu.Lock()
	if !d.scanEnabled {
		d.stateMu.Unlock()
		return
	}
	sp := d.scanParams
	ch := d.scanChannel
	d.scanChannel++
	if d.scanChannel > 39 {
		d.scanChannel = 37
	}
	ownAddr, ownTxAdd := d.ownAddressLocked(sp.OwnAddrType)
	filterDup := d.scanFilterDup
	d.stateMu.Unlock()

	phy := sp.PHY
	if phy == 0 {
		phy = PHY1M
	}

	sliceEnd := nrf52840.Micros() + sliceUs
	for int32(sliceEnd-nrf52840.Micros()) > 800 {
		if d.closing.Load() {
			return
		}
		remUs := sliceEnd - nrf52840.Micros()
		if remUs > 4_000 {
			remUs = 4_000
		}
		d.configureBLERadio(phy, ch, AdvAccessAddress, AdvCRCInit)
		rssi, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxRadioPkt[0]), remUs)
		if err != nil || !crcOK {
			continue
		}

		s0 := d.rxRadioPkt[0]
		plen := int(d.rxRadioPkt[1])
		pduType := s0 & 0x0F

		// Extended Advertising ADV_EXT_IND: follow AuxPtr to secondary channel!
		if pduType == pduAdvExtInd && plen >= 2 {
			d.followAuxAdvInd(d.rxRadioPkt[:2+plen], rssi, filterDup)
			continue
		}

		if plen < 6 || plen > 37 {
			continue
		}
		var peerAddr [6]byte
		copy(peerAddr[:], d.rxRadioPkt[2:8])
		addrType := AddrPublic
		if s0&(1<<6) != 0 {
			addrType = AddrRandom
		}

		var hciEvtType uint8
		scannable := false
		switch pduType {
		case pduAdvInd:
			hciEvtType = 0x00 // ADV_IND
			scannable = true
		case pduAdvDirectInd:
			hciEvtType = 0x01 // ADV_DIRECT_IND
		case pduAdvScanInd:
			hciEvtType = 0x02 // ADV_SCAN_IND
			scannable = true
		case pduAdvNonConnInd:
			hciEvtType = 0x03 // ADV_NONCONN_IND
		case pduScanRsp:
			hciEvtType = 0x04 // SCAN_RSP
		default:
			continue
		}

		adLen := plen - 6
		if pduType == pduAdvDirectInd {
			adLen = 0
		}
		if adLen > MaxLegacyAdvDataLen {
			adLen = MaxLegacyAdvDataLen
		}
		var adCopy [MaxLegacyAdvDataLen]byte
		copy(adCopy[:adLen], d.rxRadioPkt[8:8+adLen])

		// Active scanning: send SCAN_REQ and listen for SCAN_RSP!
		var hasRsp bool
		var rspCopy [MaxLegacyAdvDataLen]byte
		var rspLen int
		var rspRSSI int8
		if sp.Type == ScanActive && scannable && phy == PHY1M {
			reqHdr := pduScanReq
			if ownTxAdd {
				reqHdr |= 1 << 6
			}
			if addrType != AddrPublic {
				reqHdr |= 1 << 7
			}
			d.txRadioPkt[0] = reqHdr
			d.txRadioPkt[1] = 12
			copy(d.txRadioPkt[2:8], ownAddr[:])
			copy(d.txRadioPkt[8:14], peerAddr[:])

			hw := regRadio.Radio
			hw.Packetptr.Store(uint32(uintptr(unsafe.Pointer(&d.txRadioPkt[0]))))
			hw.Eventsready.Store(0)
			hw.Eventsdisabled.Store(0)
			hw.Shorts.Store((1 << 0) | (1 << 1) | (1 << 3)) // READY_START | END_DISABLE | DISABLED_RXEN
			cortexm.DSB()
			hw.Taskstxen.Store(1)
			tWait := nrf52840.Micros()
			for hw.Eventsdisabled.Load() == 0 && nrf52840.Micros()-tWait < 1_500 {
			}
			hw.Eventsdisabled.Store(0)
			hw.Packetptr.Store(uint32(uintptr(unsafe.Pointer(&d.auxRadioPkt[0]))))
			hw.Eventsaddress.Store(0)
			hw.Shorts.Store((1 << 0) | (1 << 1) | (1 << 4) | (1 << 8))
			rWait := nrf52840.Micros()
			gotAddr := false
			for nrf52840.Micros()-rWait < 420 {
				if hw.Eventsaddress.Load() != 0 {
					gotAddr = true
					break
				}
			}
			if gotAddr {
				for hw.Eventsdisabled.Load() == 0 && nrf52840.Micros()-rWait < 1_500 {
				}
				hw.Eventsdisabled.Store(0)
				if (hw.Crcstatus.Load()&1) != 0 && (d.auxRadioPkt[0]&0x0F) == pduScanRsp && int(d.auxRadioPkt[1]) >= 6 &&
					equalAddr6(d.auxRadioPkt[2:8], peerAddr[:]) {
					rspLen = int(d.auxRadioPkt[1]) - 6
					if rspLen > MaxLegacyAdvDataLen {
						rspLen = MaxLegacyAdvDataLen
					}
					copy(rspCopy[:rspLen], d.auxRadioPkt[8:8+rspLen])
					rspRSSI = -int8(hw.Rssisample.Load() & 0x7F)
					hasRsp = true
				}
			} else {
				radio.Disable()
			}
		}

		d.emitLegacyAdvReport(hciEvtType, addrType, peerAddr, adCopy[:adLen], rssi, filterDup)
		if hasRsp {
			d.emitLegacyAdvReport(0x04, addrType, peerAddr, rspCopy[:rspLen], rspRSSI, filterDup)
		}
	}
}

func (d *Device) followAuxAdvInd(extPDU []byte, priRSSI int8, filterDup bool) {
	rxTimeUs := nrf52840.Micros()
	extHdrLen := int(extPDU[2] & 0x3F)
	if extHdrLen < 1 || 3+extHdrLen > len(extPDU) {
		return
	}
	flags := extPDU[3]
	pos := 4
	var peerAddr [6]byte
	hasAddr := false
	addrType := AddrPublic
	if extPDU[0]&(1<<6) != 0 {
		addrType = AddrRandom
	}
	if flags&(1<<0) != 0 && pos+6 <= 3+extHdrLen { // AdvA
		copy(peerAddr[:], extPDU[pos:pos+6])
		hasAddr = true
		pos += 6
	}
	if flags&(1<<1) != 0 { // TargetA
		pos += 6
	}
	if flags&(1<<2) != 0 { // CTEInfo
		pos += 1
	}
	var sid uint8
	if flags&(1<<3) != 0 && pos+2 <= 3+extHdrLen { // ADI
		adi := binary.LittleEndian.Uint16(extPDU[pos : pos+2])
		sid = uint8((adi >> 12) & 0x0F)
		pos += 2
	}
	if flags&(1<<4) == 0 || pos+3 > 3+extHdrLen {
		return
	}
	var rawAux [3]byte
	copy(rawAux[:], extPDU[pos:pos+3])
	auxCh, offsetUs, auxPHY := DecodeAuxPtr(rawAux)
	if auxCh > 36 || offsetUs > 50_000 {
		return
	}

	d.configureBLERadio(auxPHY, auxCh, AdvAccessAddress, AdvCRCInit)
	elapsed := nrf52840.Micros() - rxTimeUs
	if offsetUs > elapsed+120 {
		nrf52840.DelayMicros(offsetUs - elapsed - 120)
	}
	auxRSSI, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.auxRadioPkt[0]), 3_500)
	if err != nil || !crcOK {
		return
	}
	auxLen := int(d.auxRadioPkt[1])
	if (d.auxRadioPkt[0]&0x0F) != pduAdvExtInd || auxLen < 1 {
		return
	}
	auxHdrLen := int(d.auxRadioPkt[2] & 0x3F)
	if 1+auxHdrLen > auxLen {
		return
	}
	if auxHdrLen >= 1 {
		aFlags := d.auxRadioPkt[3]
		aPos := 4
		if aFlags&(1<<0) != 0 && aPos+6 <= 3+auxHdrLen {
			copy(peerAddr[:], d.auxRadioPkt[aPos:aPos+6])
			hasAddr = true
			if d.auxRadioPkt[0]&(1<<6) != 0 {
				addrType = AddrRandom
			}
			aPos += 6
		}
		if aFlags&(1<<1) != 0 {
			aPos += 6
		}
		if aFlags&(1<<2) != 0 {
			aPos += 1
		}
		if aFlags&(1<<3) != 0 && aPos+2 <= 3+auxHdrLen {
			adi := binary.LittleEndian.Uint16(d.auxRadioPkt[aPos : aPos+2])
			sid = uint8((adi >> 12) & 0x0F)
		}
	}
	if !hasAddr {
		return
	}
	adStart := 3 + auxHdrLen
	adEnd := 2 + auxLen
	if adStart > adEnd || adEnd > len(d.auxRadioPkt) {
		return
	}
	ad := d.auxRadioPkt[adStart:adEnd]
	if auxRSSI == 0 {
		auxRSSI = priRSSI
	}
	d.emitExtendedAdvReport(addrType, peerAddr, PHY1M, auxPHY, sid, ad, auxRSSI, filterDup)
}

func (d *Device) checkDupLocked(evtType uint8, addr [6]byte) bool {
	for i := range d.dupCache {
		if d.dupCache[i].valid && d.dupCache[i].evtType == evtType && d.dupCache[i].addr == addr {
			return true
		}
	}
	d.dupCache[d.dupPos] = dupEntry{addr: addr, evtType: evtType, valid: true}
	d.dupPos = (d.dupPos + 1) % dupCacheCap
	return false
}

func (d *Device) emitLegacyAdvReport(evtType uint8, addrType AddrType, leAddr [6]byte, ad []byte, rssi int8, filterDup bool) {
	d.stateMu.Lock()
	if d.addrResEnable && addrType == AddrRandom && d.resolvingCnt > 0 {
		if _, ok := crypto.ResolveRPA(leAddr, d.resolvingIRKs[:d.resolvingCnt]); ok {
			addrType = AddrRPAOrRandom
		}
	}
	if filterDup && d.checkDupLocked(evtType, leAddr) {
		d.stateMu.Unlock()
		return
	}
	d.stateMu.Unlock()

	var evt [48]byte
	dlen := len(ad)
	if dlen > MaxLegacyAdvDataLen {
		dlen = MaxLegacyAdvDataLen
	}
	evt[0] = EventLEMeta
	evt[1] = byte(12 + dlen)
	evt[2] = LESubeventAdvertisingReport
	evt[3] = 1 // Num_Reports
	evt[4] = evtType
	evt[5] = byte(addrType)
	copy(evt[6:12], leAddr[:])
	evt[12] = byte(dlen)
	copy(evt[13:13+dlen], ad[:dlen])
	evt[13+dlen] = byte(rssi)
	d.enqueueHCI(PacketEvent, evt[:14+dlen])
}

func (d *Device) emitExtendedAdvReport(addrType AddrType, leAddr [6]byte, priPHY, secPHY PHY, sid uint8, ad []byte, rssi int8, filterDup bool) {
	d.stateMu.Lock()
	if filterDup && d.checkDupLocked(0x80|sid, leAddr) {
		d.stateMu.Unlock()
		return
	}
	d.stateMu.Unlock()

	dlen := len(ad)
	if dlen > 228 {
		dlen = 228
	}
	var evt [256]byte
	evt[0] = EventLEMeta
	evt[1] = byte(26 + dlen)
	evt[2] = LESubeventExtendedAdvertisingReport
	evt[3] = 1
	binary.LittleEndian.PutUint16(evt[4:6], 0x0001) // Connectable extended advertising
	evt[6] = byte(addrType)
	copy(evt[7:13], leAddr[:])
	evt[13] = byte(priPHY)
	evt[14] = byte(secPHY)
	evt[15] = sid
	evt[16] = 0x7F // TxPower N/A
	evt[17] = byte(rssi)
	binary.LittleEndian.PutUint16(evt[18:20], 0)
	evt[20] = 0
	evt[27] = byte(dlen)
	copy(evt[28:28+dlen], ad[:dlen])
	d.enqueueHCI(PacketEvent, evt[:28+dlen])
}
