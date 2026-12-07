// Package bluetooth implements a pure-Go Bluetooth Low Energy 5.4 Link Layer
// and H4 Host Controller Interface (HCI) controller for the Nordic
// Semiconductor nRF52840 2.4 GHz transceiver (NRF_RADIO + hardware ECB/CCM/AAR).
//
// It matches the standard SiGo H4 HCI controller API (Init, Close, Reset,
// Command, WritePacket, ReadPacket, Address, SetRandomAddress, LocalVersion,
// and advertising/scanning helpers) shared by cypress/cyw4343w/bluetooth and
// espressif/esp32/bluetooth, while supporting BLE 5.4 features including 1M,
// 2M, and Coded (S=8 125 kbps / S=2 500 kbps) PHYs, Extended and Periodic
// Advertising, CSA #2 channel hopping, Direction Finding Constant Tone
// Extension (CTE), and peripheral connections.
package bluetooth

import (
	"encoding/binary"
	"time"
)

// PacketType is the Bluetooth H4 packet indicator byte.
type PacketType uint8

const (
	PacketCommand PacketType = 0x01
	PacketACL     PacketType = 0x02
	PacketSCO     PacketType = 0x03
	PacketEvent   PacketType = 0x04
	PacketISO     PacketType = 0x05
)

// Standard Bluetooth HCI opcodes.
const (
	// Controller & Baseband Commands (OGF 0x03)
	OpDisconnect   uint16 = 0x0406
	OpSetEventMask uint16 = 0x0C01
	OpReset        uint16 = 0x0C03

	// Informational Parameters (OGF 0x04)
	OpReadLocalVersion           uint16 = 0x1001
	OpReadLocalSupportedCommands uint16 = 0x1002
	OpReadLocalSupportedFeatures uint16 = 0x1003
	OpReadBDAddr                 uint16 = 0x1009

	// LE Controller Commands (OGF 0x08)
	OpLESetEventMask                        uint16 = 0x2001
	OpLEReadBufferSize                      uint16 = 0x2002
	OpLEReadLocalSupportedFeatures          uint16 = 0x2003
	OpLESetRandomAddress                    uint16 = 0x2005
	OpLESetAdvertisingParameters            uint16 = 0x2006
	OpLEReadAdvertisingChannelTxPower       uint16 = 0x2007
	OpLESetAdvertisingData                  uint16 = 0x2008
	OpLESetScanResponseData                 uint16 = 0x2009
	OpLESetAdvertisingEnable                uint16 = 0x200A
	OpLESetScanParameters                   uint16 = 0x200B
	OpLESetScanEnable                       uint16 = 0x200C
	OpLECreateConnection                    uint16 = 0x200D
	OpLECreateConnectionCancel              uint16 = 0x200E
	OpLEReadFilterAcceptListSize            uint16 = 0x200F
	OpLEClearFilterAcceptList               uint16 = 0x2010
	OpLEEncrypt                             uint16 = 0x2017
	OpLERand                                uint16 = 0x2018
	OpLESetDataLength                       uint16 = 0x2022
	OpLEAddDeviceToResolvingList            uint16 = 0x2027
	OpLEClearResolvingList                  uint16 = 0x2029
	OpLEReadResolvingListSize               uint16 = 0x202A
	OpLESetAddressResolutionEnable          uint16 = 0x202D
	OpLEReadPHY                             uint16 = 0x2030
	OpLESetDefaultPHY                       uint16 = 0x2031
	OpLESetPHY                              uint16 = 0x2032
	OpLESetAdvertisingSetRandomAddress      uint16 = 0x2035
	OpLESetExtendedAdvertisingParameters    uint16 = 0x2036
	OpLESetExtendedAdvertisingData          uint16 = 0x2037
	OpLESetExtendedScanResponseData         uint16 = 0x2038
	OpLESetExtendedAdvertisingEnable        uint16 = 0x2039
	OpLESetPeriodicAdvertisingParameters    uint16 = 0x203E
	OpLESetPeriodicAdvertisingData          uint16 = 0x203F
	OpLESetPeriodicAdvertisingEnable        uint16 = 0x2040
	OpLESetExtendedScanParameters           uint16 = 0x2041
	OpLESetExtendedScanEnable               uint16 = 0x2042
	OpLESetConnectionlessCTETransmitParams  uint16 = 0x2051
	OpLESetConnectionlessCTETransmitEnable  uint16 = 0x2052
)

// Standard HCI Event codes and LE Meta Subevent codes.
const (
	EventDisconnectionComplete uint8 = 0x05
	EventEncryptionChange      uint8 = 0x08
	EventCommandComplete       uint8 = 0x0E
	EventCommandStatus         uint8 = 0x0F
	EventNumberOfCompletedPkts uint8 = 0x13
	EventLEMeta                uint8 = 0x3E

	LESubeventConnectionComplete         uint8 = 0x01
	LESubeventAdvertisingReport          uint8 = 0x02
	LESubeventConnectionUpdateComplete   uint8 = 0x03
	LESubeventDataLengthChange           uint8 = 0x07
	LESubeventEnhancedConnectionComplete uint8 = 0x0A
	LESubeventPHYUpdateComplete          uint8 = 0x0C
	LESubeventExtendedAdvertisingReport  uint8 = 0x0D
)

// Bluetooth Core Specification v5.4 constants reported by LocalVersion.
const (
	CoreSpecVersion5_4        uint8  = 0x0D
	NordicCompanyID           uint16 = 0x0059
	AdvAccessAddress          uint32 = 0x8E89BED6
	AdvCRCInit                uint32 = 0x00555555
	MaxLegacyAdvDataLen              = 31
	MaxExtendedAdvDataLen            = 240
)

// BLE Advertising Data (AD) Common Data Types.
const (
	ADTypeFlags                 uint8 = 0x01
	ADTypeIncompleteUUID16      uint8 = 0x02
	ADTypeCompleteUUID16        uint8 = 0x03
	ADTypeIncompleteUUID128     uint8 = 0x06
	ADTypeCompleteUUID128       uint8 = 0x07
	ADTypeShortenedLocalName    uint8 = 0x08
	ADTypeCompleteLocalName     uint8 = 0x09
	ADTypeTxPowerLevel          uint8 = 0x0A
	ADTypeServiceData16         uint8 = 0x16
	ADTypePBAdv                 uint8 = 0x29
	ADTypeMeshMessage           uint8 = 0x2A
	ADTypeMeshBeacon            uint8 = 0x2B
	ADTypeManufacturerSpecific  uint8 = 0xFF

	ADFlagLELimitedDiscoverable uint8 = 0x01
	ADFlagLEGeneralDiscoverable uint8 = 0x02
	ADFlagBREDRNotSupported     uint8 = 0x04
)

// PHY selects the BLE physical layer modulation and coding scheme.
type PHY uint8

const (
	PHY1M      PHY = 1 // 1 Mbps GFSK
	PHY2M      PHY = 2 // 2 Mbps GFSK (BLE 5.0+)
	PHYCodedS8 PHY = 3 // 125 kbps Coded Long-Range S=8 (BLE 5.0+)
	PHYCodedS2 PHY = 4 // 500 kbps Coded Long-Range S=2 (BLE 5.0+)
)

// TxPower selects the BLE transmit power in dBm on nRF52840 (-40..+8 dBm).
type TxPower int8

const (
	TxPowerNeg40dBm TxPower = -40
	TxPowerNeg20dBm TxPower = -20
	TxPowerNeg16dBm TxPower = -16
	TxPowerNeg12dBm TxPower = -12
	TxPowerNeg8dBm  TxPower = -8
	TxPowerNeg4dBm  TxPower = -4
	TxPower0dBm     TxPower = 0
	TxPowerPos2dBm  TxPower = 2
	TxPowerPos4dBm  TxPower = 4
	TxPowerPos6dBm  TxPower = 6
	TxPowerPos8dBm  TxPower = 8
)

// CTEMode selects BLE 5.1-5.4 Direction Finding Constant Tone Extension mode.
type CTEMode uint8

const (
	CTEDisabled CTEMode = 0
	CTEAoA      CTEMode = 1 // Angle of Arrival
	CTEAoD1us   CTEMode = 2 // Angle of Departure (1 us slots)
	CTEAoD2us   CTEMode = 3 // Angle of Departure (2 us slots)
)

// Config configures the nRF52840 BLE 5.4 controller.
type Config struct {
	TxPower        TxPower
	PrimaryPHY     PHY
	SecondaryPHY   PHY
	RandomAddress  [6]byte
	CommandTimeout time.Duration
}

// DefaultConfig returns the recommended nRF52840 BLE 5.4 configuration (+4 dBm, 1M/2M PHYs).
func DefaultConfig() Config {
	return Config{
		TxPower:        TxPowerPos4dBm,
		PrimaryPHY:     PHY1M,
		SecondaryPHY:   PHY2M,
		CommandTimeout: 2 * time.Second,
	}
}

// Error is returned when the BLE controller reports a non-zero HCI status code.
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

type driverError string

func (e driverError) Error() string { return string(e) }

const (
	ErrNotInitialized     driverError = "bluetooth: driver not initialized"
	ErrAlreadyInitialized driverError = "bluetooth: driver already initialized"
	ErrInvalidArg         driverError = "bluetooth: invalid argument"
	ErrTimeout            driverError = "bluetooth: timeout"
	ErrBadPacket          driverError = "bluetooth: malformed packet"
	ErrBufferTooSmall     driverError = "bluetooth: buffer too small"
	ErrRadioBusy          driverError = "bluetooth: radio owned by another protocol"
)

// LocalVersion holds the HCI Read_Local_Version_Information response.
type LocalVersion struct {
	HCIVersion    uint8
	HCIRevision   uint16
	LMPVersion    uint8
	Manufacturer  uint16
	LMPSubversion uint16
}

// AddrType identifies a BLE device address type.
type AddrType uint8

const (
	AddrPublic      AddrType = 0x00
	AddrRandom      AddrType = 0x01
	AddrRPAOrPublic AddrType = 0x02
	AddrRPAOrRandom AddrType = 0x03
)

// AdvType selects the legacy BLE advertising PDU type.
type AdvType uint8

const (
	AdvInd               AdvType = 0x00 // Connectable and scannable undirected
	AdvDirectIndHighDuty AdvType = 0x01 // Connectable high duty cycle directed
	AdvScanInd           AdvType = 0x02 // Scannable undirected
	AdvNonConnInd        AdvType = 0x03 // Non-connectable undirected
	AdvDirectIndLowDuty  AdvType = 0x04 // Connectable low duty cycle directed
)

// AdvChannelMap selects primary BLE advertising channels (37, 38, 39).
type AdvChannelMap uint8

const (
	AdvChannel37  AdvChannelMap = 1 << 0
	AdvChannel38  AdvChannelMap = 1 << 1
	AdvChannel39  AdvChannelMap = 1 << 2
	AdvChannelAll AdvChannelMap = AdvChannel37 | AdvChannel38 | AdvChannel39
)

// AdvertisingParams configures legacy BLE advertising.
type AdvertisingParams struct {
	MinInterval  uint16
	MaxInterval  uint16
	Type         AdvType
	OwnAddrType  AddrType
	PeerAddrType AddrType
	PeerAddr     [6]byte // MSB first
	ChannelMap   AdvChannelMap
	FilterPolicy uint8
}

// DefaultAdvertisingParams returns 100 ms connectable/scannable undirected
// advertising across channels 37, 38, and 39 using the chip's random static address.
func DefaultAdvertisingParams() AdvertisingParams {
	return AdvertisingParams{
		MinInterval: 0x00A0,
		MaxInterval: 0x00F0,
		Type:        AdvInd,
		OwnAddrType: AddrRandom,
		ChannelMap:  AdvChannelAll,
	}
}

// ExtendedAdvertisingParams configures BLE 5.0-5.4 Extended Advertising
// (ADV_EXT_IND on PrimaryPHY pointing via AuxPtr to AUX_ADV_IND on SecondaryPHY).
type ExtendedAdvertisingParams struct {
	Interval        uint16 // 0.625 ms units (default 160 = 100 ms)
	PrimaryPHY      PHY    // PHY1M or PHYCodedS8
	SecondaryPHY    PHY    // PHY1M, PHY2M, PHYCodedS8, or PHYCodedS2
	SID             uint8  // Advertising Set ID 0..15
	AuxDataChannel  uint8  // Secondary channel 0..36 (default 9)
	Connectable     bool
	OwnAddrType     AddrType
	CTEMode         CTEMode // Optional BLE 5.1-5.4 CTE mode
	CTELength8us    uint8   // 2..20 (16..160 us)
}

// ScanType selects passive vs active (SCAN_REQ) BLE scanning.
type ScanType uint8

const (
	ScanPassive ScanType = 0x00
	ScanActive  ScanType = 0x01
)

// ScanParams configures BLE scan timing and PHY selection.
type ScanParams struct {
	Type         ScanType
	Interval     uint16
	Window       uint16
	OwnAddrType  AddrType
	FilterPolicy uint8
	PHY          PHY // Zero defaults to PHY1M; may also be PHYCodedS8 or PHY2M
}

// DefaultScanParams returns active BLE scanning (60 ms interval, 30 ms window).
func DefaultScanParams() ScanParams {
	return ScanParams{
		Type:        ScanActive,
		Interval:    0x0060,
		Window:      0x0030,
		OwnAddrType: AddrRandom,
		PHY:         PHY1M,
	}
}

// AdvReport represents a decoded BLE advertisement or scan response.
type AdvReport struct {
	EventType uint8
	AddrType  AddrType
	Addr      [6]byte // MSB first (AA:BB:CC:DD:EE:FF)
	Data      []byte
	RSSI      int8
	PHY       PHY
	SID       uint8
}

// LocalName extracts Complete (0x09) or Shortened (0x08) Local Name from r.Data.
func (r AdvReport) LocalName() string {
	short := ""
	d := r.Data
	for len(d) >= 2 {
		adLen := int(d[0])
		if adLen == 0 || 1+adLen > len(d) {
			break
		}
		adType := d[1]
		val := d[2 : 1+adLen]
		if adType == ADTypeCompleteLocalName {
			return string(val)
		}
		if adType == ADTypeShortenedLocalName && short == "" {
			short = string(val)
		}
		d = d[1+adLen:]
	}
	return short
}

// BuildAdvData encodes BLE Advertising Data containing a Flags AD element (when
// flags != 0) and a Complete/Shortened Local Name AD element within 31 bytes.
func BuildAdvData(flags uint8, name string) []byte {
	var out [MaxLegacyAdvDataLen]byte
	n := 0
	if flags != 0 {
		out[0] = 2
		out[1] = ADTypeFlags
		out[2] = flags
		n = 3
	}
	if len(name) > 0 && n+2 < len(out) {
		rem := len(out) - (n + 2)
		adType := ADTypeCompleteLocalName
		nameLen := len(name)
		if nameLen > rem {
			nameLen = rem
			adType = ADTypeShortenedLocalName
		}
		out[n] = byte(1 + nameLen)
		out[n+1] = adType
		copy(out[n+2:], name[:nameLen])
		n += 2 + nameLen
	}
	res := make([]byte, n)
	copy(res, out[:n])
	return res
}

// ParseAdvReports decodes all BLE legacy (0x02) or extended (0x0D) advertising
// reports contained in an HCI Event packet and invokes fn for each report.
func ParseAdvReports(eventPacket []byte, fn func(AdvReport)) bool {
	if len(eventPacket) < 4 || eventPacket[0] != EventLEMeta {
		return false
	}
	paramLen := int(eventPacket[1])
	if 2+paramLen > len(eventPacket) || paramLen < 2 {
		return false
	}
	meta := eventPacket[2 : 2+paramLen]
	subevent := meta[0]

	switch subevent {
	case LESubeventAdvertisingReport:
		numReports := int(meta[1])
		p := meta[2:]
		for i := 0; i < numReports; i++ {
			if len(p) < 10 {
				break
			}
			evtType := p[0]
			addrType := AddrType(p[1])
			var addr [6]byte
			for j := 0; j < 6; j++ {
				addr[j] = p[7-j]
			}
			dlen := int(p[8])
			if 9+dlen+1 > len(p) {
				break
			}
			data := p[9 : 9+dlen]
			rssi := int8(p[9+dlen])
			if fn != nil {
				fn(AdvReport{
					EventType: evtType,
					AddrType:  addrType,
					Addr:      addr,
					Data:      data,
					RSSI:      rssi,
					PHY:       PHY1M,
				})
			}
			p = p[9+dlen+1:]
		}
		return true

	case LESubeventExtendedAdvertisingReport:
		numReports := int(meta[1])
		p := meta[2:]
		for i := 0; i < numReports; i++ {
			if len(p) < 24 {
				break
			}
			evtType := uint8(binary.LittleEndian.Uint16(p[0:2]))
			addrType := AddrType(p[2])
			var addr [6]byte
			for j := 0; j < 6; j++ {
				addr[j] = p[8-j]
			}
			priPHY := PHY(p[9])
			secPHY := PHY(p[10])
			phy := secPHY
			if phy == 0 {
				phy = priPHY
			}
			sid := p[11]
			rssi := int8(p[13])
			dlen := int(p[23])
			if 24+dlen > len(p) {
				break
			}
			data := p[24 : 24+dlen]
			if fn != nil {
				fn(AdvReport{
					EventType: evtType,
					AddrType:  addrType,
					Addr:      addr,
					Data:      data,
					RSSI:      rssi,
					PHY:       phy,
					SID:       sid,
				})
			}
			p = p[24+dlen:]
		}
		return true
	}
	return false
}

// BLE Data Channel Frequency Table (channels 0..36) and Primary Adv Channels (37..39).
func ChannelFrequencyMHz(ch uint8) uint16 {
	switch {
	case ch <= 10:
		return 2404 + uint16(ch)*2
	case ch <= 36:
		return 2428 + uint16(ch-11)*2
	case ch == 37:
		return 2402
	case ch == 38:
		return 2426
	case ch == 39:
		return 2480
	default:
		return 2402
	}
}

// CSA2Channel computes the BLE 5.0-5.4 Channel Selection Algorithm #2 (CSA #2)
// data channel index (0..36) for eventCounter and channelIdentifier
// (channelID = uint16(accessAddr>>16) ^ uint16(accessAddr&0xFFFF)) over chMap
// (5-byte bitmask of 37 data channels).
func CSA2Channel(eventCounter uint16, channelID uint16, chMap [5]byte) uint8 {
	prnE := csa2PRNE(eventCounter, channelID)
	usedCount := uint8(0)
	var remapTable [37]uint8
	for ch := uint8(0); ch < 37; ch++ {
		if chMap[ch>>3]&(1<<(ch&7)) != 0 {
			remapTable[usedCount] = ch
			usedCount++
		}
	}
	if usedCount == 0 {
		return 0
	}
	unmapped := uint8(prnE % 37)
	if chMap[unmapped>>3]&(1<<(unmapped&7)) != 0 {
		return unmapped
	}
	remapIdx := (uint32(usedCount) * uint32(prnE)) >> 16
	return remapTable[remapIdx]
}

func permute16(v uint16) uint16 {
	swapBits := func(b byte) byte {
		b = (b&0xF0)>>4 | (b&0x0F)<<4
		b = (b&0xCC)>>2 | (b&0x33)<<2
		b = (b&0xAA)>>1 | (b&0x55)<<1
		return b
	}
	lo := swapBits(byte(v))
	hi := swapBits(byte(v >> 8))
	return uint16(hi)<<8 | uint16(lo)
}

func mam16(a, b uint16) uint16 {
	return uint16((17*uint32(a) + uint32(b)) & 0xFFFF)
}

func csa2PRNE(counter, channelID uint16) uint16 {
	v := counter ^ channelID
	v = mam16(permute16(v), channelID)
	v = mam16(permute16(v), channelID)
	v = mam16(permute16(v), channelID)
	return v ^ channelID
}

// EncodeAuxPtr encodes the 3-byte BLE 5.0+ Extended Header AuxPtr field pointing
// from ADV_EXT_IND on a primary advertising channel to AUX_ADV_IND on auxCh
// after offsetUs microseconds on auxPHY.
func EncodeAuxPtr(auxCh uint8, offsetUs uint32, auxPHY PHY) [3]byte {
	var out [3]byte
	units300 := false
	units := offsetUs / 30
	if units > 0x1FFF {
		units300 = true
		units = offsetUs / 300
	}
	if units > 0x1FFF {
		units = 0x1FFF
	}
	out[0] = (auxCh & 0x3F) // CA=0 (51-500 ppm), OffsetUnits in bit 7
	if units300 {
		out[0] |= 1 << 7
	}
	phyCode := uint8(0) // 0=1M, 1=2M, 2=Coded
	switch auxPHY {
	case PHY2M:
		phyCode = 1
	case PHYCodedS8, PHYCodedS2:
		phyCode = 2
	}
	out[1] = byte(units & 0xFF)
	out[2] = byte((units>>8)&0x1F) | ((phyCode & 0x07) << 5)
	return out
}

// DecodeAuxPtr decodes a 3-byte BLE 5.0+ AuxPtr extended header field.
func DecodeAuxPtr(raw [3]byte) (auxCh uint8, offsetUs uint32, auxPHY PHY) {
	auxCh = raw[0] & 0x3F
	units := uint32(raw[1]) | (uint32(raw[2]&0x1F) << 8)
	if raw[0]&(1<<7) != 0 {
		offsetUs = units * 300
	} else {
		offsetUs = units * 30
	}
	switch (raw[2] >> 5) & 0x07 {
	case 1:
		auxPHY = PHY2M
	case 2:
		auxPHY = PHYCodedS8
	default:
		auxPHY = PHY1M
	}
	return auxCh, offsetUs, auxPHY
}
