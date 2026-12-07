// Package bluetooth drives the integrated Bluetooth Low Energy (BLE 5.0)
// controller of Espressif ESP32-series SoCs (currently ESP32-C3) over its
// internal Virtual HCI (VHCI) interface, sharing the 2.4 GHz RF PHY and
// hardware/software coexistence arbiter with pkg.si-go.dev/drivers/espressif/esp32/wifi.
//
// Once initialized, the controller speaks standard Bluetooth H4 HCI through
// Command, WritePacket, and ReadPacket (matching the API of other SiGo HCI
// controllers such as cypress/cyw4343w/bluetooth), and also exposes convenient
// helpers for BLE advertising and scanning.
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
	OpSetEventMask uint16 = 0x0C01
	OpReset        uint16 = 0x0C03

	// Informational Parameters (OGF 0x04)
	OpReadLocalVersion           uint16 = 0x1001
	OpReadLocalSupportedCommands uint16 = 0x1002
	OpReadLocalSupportedFeatures uint16 = 0x1003
	OpReadBDAddr                 uint16 = 0x1009

	// LE Controller Commands (OGF 0x08)
	OpLESetEventMask                      uint16 = 0x2001
	OpLEReadBufferSize                    uint16 = 0x2002
	OpLEReadLocalSupportedFeatures        uint16 = 0x2003
	OpLESetRandomAddress                  uint16 = 0x2005
	OpLESetAdvertisingParameters          uint16 = 0x2006
	OpLEReadAdvertisingChannelTxPower     uint16 = 0x2007
	OpLESetAdvertisingData                uint16 = 0x2008
	OpLESetScanResponseData               uint16 = 0x2009
	OpLESetAdvertisingEnable              uint16 = 0x200A
	OpLESetScanParameters                 uint16 = 0x200B
	OpLESetScanEnable                     uint16 = 0x200C
	OpLECreateConnection                  uint16 = 0x200D
	OpLECreateConnectionCancel            uint16 = 0x200E
	OpLEReadFilterAcceptListSize          uint16 = 0x200F
	OpLEClearFilterAcceptList             uint16 = 0x2010
	OpLERand                              uint16 = 0x2018
	OpLESetDataLength                     uint16 = 0x2022
	OpLESetDefaultPHY                     uint16 = 0x2031
	OpLESetAdvertisingSetRandomAddress    uint16 = 0x2035
	OpLESetExtendedAdvertisingParameters  uint16 = 0x2036
	OpLESetExtendedAdvertisingData        uint16 = 0x2037
	OpLESetExtendedScanResponseData       uint16 = 0x2038
	OpLESetExtendedAdvertisingEnable      uint16 = 0x2039
	OpLESetExtendedScanParameters         uint16 = 0x2041
	OpLESetExtendedScanEnable             uint16 = 0x2042
	OpLEExtendedCreateConnection          uint16 = 0x2043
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
	LESubeventEnhancedConnectionComplete uint8 = 0x0A
	LESubeventExtendedAdvertisingReport  uint8 = 0x0D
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
	ADTypeManufacturerSpecific  uint8 = 0xFF

	ADFlagLELimitedDiscoverable uint8 = 0x01
	ADFlagLEGeneralDiscoverable uint8 = 0x02
	ADFlagBREDRNotSupported     uint8 = 0x04
)

// TxPower selects the default BLE transmit power level.
type TxPower uint8

const (
	TxPowerDefault TxPower = iota // Defaults to TxPowerP9 (+9 dBm)
	TxPowerN15                    // -15 dBm
	TxPowerN12                    // -12 dBm
	TxPowerN9                     // -9 dBm
	TxPowerN6                     // -6 dBm
	TxPowerN3                     // -3 dBm
	TxPowerN0                     // 0 dBm
	TxPowerP3                     // +3 dBm
	TxPowerP6                     // +6 dBm
	TxPowerP9                     // +9 dBm
	TxPowerP12                    // +12 dBm
	TxPowerP15                    // +15 dBm
	TxPowerP18                    // +18 dBm
	TxPowerP20                    // +20 dBm
)

func (p TxPower) espPowerIndex() uint8 {
	// Matches esp_power_level_t in esp_bt.h (ESP_PWR_LVL_N15 == 3 .. ESP_PWR_LVL_P20 == 15).
	switch p {
	case TxPowerN15:
		return 3
	case TxPowerN12:
		return 4
	case TxPowerN9:
		return 5
	case TxPowerN6:
		return 6
	case TxPowerN3:
		return 7
	case TxPowerN0:
		return 8
	case TxPowerP3:
		return 9
	case TxPowerP6:
		return 10
	case TxPowerP12:
		return 12
	case TxPowerP15:
		return 13
	case TxPowerP18:
		return 14
	case TxPowerP20:
		return 15
	default: // TxPowerDefault, TxPowerP9
		return 11
	}
}

// Antenna selects the RF antenna port (Antenna0 on single-antenna boards).
type Antenna uint8

const (
	Antenna0 Antenna = 0
	Antenna1 Antenna = 1
)

// Config configures the ESP32-C3 BLE 5.0 controller.
type Config struct {
	// MaxConnections is the maximum number of concurrent BLE activities /
	// connections [1..10]. Zero defaults to 6.
	MaxConnections uint8

	// TxPower selects the default BLE transmit power. Zero defaults to +9 dBm.
	TxPower TxPower

	// TxAntenna and RxAntenna select the default TX/RX antenna ports.
	TxAntenna Antenna
	RxAntenna Antenna

	// ScanDuplicateListSize sets the controller's duplicate scan filter cache
	// capacity [10..1000]. Zero defaults to 100.
	ScanDuplicateListSize uint16

	// ScanDuplicateRefreshSeconds sets how often the duplicate filter cache is
	// refreshed [0..1000].
	ScanDuplicateRefreshSeconds uint16

	// CCAThreshold sets the absolute hardware CCA busy threshold in -dBm
	// [20..100]. Zero defaults to 75 (-75 dBm).
	CCAThreshold uint8

	// RandomAddress configures an initial BLE static/resolvable random address
	// (MSB first) via LE_Set_Random_Address during Initialize/Init when
	// non-zero.
	RandomAddress [6]byte

	// CommandTimeout bounds each synchronous HCI Command call. Zero defaults
	// to 2 seconds.
	CommandTimeout time.Duration

	// Debug enables diagnostic UART output from the radio/PHY/coex layer.
	Debug bool
}

// DefaultConfig returns the recommended ESP32-C3 BLE controller configuration.
func DefaultConfig() Config {
	return Config{
		MaxConnections:        6,
		TxPower:               TxPowerP9,
		TxAntenna:             Antenna0,
		RxAntenna:             Antenna0,
		ScanDuplicateListSize: 100,
		CCAThreshold:          75,
		CommandTimeout:        2 * time.Second,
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
	ErrControllerInit     driverError = "bluetooth: controller initialization failed"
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

// AdvertisingParams configures BLE legacy advertising parameters.
// MinInterval and MaxInterval are in 0.625 ms units (e.g. 0x00A0 = 100 ms).
type AdvertisingParams struct {
	MinInterval  uint16
	MaxInterval  uint16
	Type         AdvType
	OwnAddrType  AddrType
	PeerAddrType AddrType
	PeerAddr     [6]byte
	ChannelMap   AdvChannelMap
	FilterPolicy uint8
}

// DefaultAdvertisingParams returns 100 ms connectable/scannable undirected
// advertising across channels 37, 38, and 39 using the controller's public
// BD_ADDR.
func DefaultAdvertisingParams() AdvertisingParams {
	return AdvertisingParams{
		MinInterval: 0x00A0, // 100 ms
		MaxInterval: 0x00F0, // 150 ms
		Type:        AdvInd,
		OwnAddrType: AddrPublic,
		ChannelMap:  AdvChannelAll,
	}
}

// ScanType selects passive vs active (SCAN_REQ) BLE scanning.
type ScanType uint8

const (
	ScanPassive ScanType = 0x00
	ScanActive  ScanType = 0x01
)

// ScanParams configures BLE legacy scan timing and address parameters.
// Interval and Window are in 0.625 ms units (e.g. 0x0050 = 50 ms).
type ScanParams struct {
	Type         ScanType
	Interval     uint16
	Window       uint16
	OwnAddrType  AddrType
	FilterPolicy uint8
}

// DefaultScanParams returns active BLE scanning with a 60 ms interval and
// 30 ms scan window.
func DefaultScanParams() ScanParams {
	return ScanParams{
		Type:        ScanActive,
		Interval:    0x0060, // 60 ms
		Window:      0x0030, // 30 ms
		OwnAddrType: AddrPublic,
	}
}

// AdvReport represents a decoded BLE advertisement or scan response received
// in an HCI LE Advertising Report (0x02) or LE Extended Advertising Report
// (0x0D) subevent.
type AdvReport struct {
	EventType uint8
	AddrType  AddrType
	Addr      [6]byte // MSB first (human-readable order, e.g. AA:BB:CC:DD:EE:FF)
	Data      []byte
	RSSI      int8
}

// LocalName extracts the Complete Local Name (0x09) or Shortened Local Name
// (0x08) AD structure from r.Data, if present.
func (r AdvReport) LocalName() string {
	short := ""
	d := r.Data
	for len(d) >= 2 {
		adLen := int(d[0])
		if adLen == 0 {
			break
		}
		if 1+adLen > len(d) {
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
// flags != 0) and a Complete/Shortened Local Name AD element (fitting within
// the 31-byte legacy BLE advertising payload limit).
func BuildAdvData(flags uint8, name string) []byte {
	var out [31]byte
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

// ParseAdvReports decodes all BLE advertising reports contained in an HCI Event
// packet (without the H4 PacketEvent indicator byte, as returned by ReadPacket)
// and invokes fn for each report. Returns true if eventPacket was an LE
// Advertising Report or LE Extended Advertising Report event.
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
			// Event_Type(1) + Address_Type(1) + Address(6) + Data_Length(1) + Data(N) + RSSI(1)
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
				})
			}
			p = p[9+dlen+1:]
		}
		return true

	case LESubeventExtendedAdvertisingReport:
		numReports := int(meta[1])
		p := meta[2:]
		for i := 0; i < numReports; i++ {
			// Event_Type(2) + Addr_Type(1) + Addr(6) + Primary_PHY(1) + Secondary_PHY(1) +
			// SID(1) + Tx_Power(1) + RSSI(1) + Periodic_Adv_Int(2) + Direct_Addr_Type(1) +
			// Direct_Addr(6) + Data_Length(1) + Data(N) = 24 + N bytes.
			if len(p) < 24 {
				break
			}
			evtType := uint8(binary.LittleEndian.Uint16(p[0:2]))
			addrType := AddrType(p[2])
			var addr [6]byte
			for j := 0; j < 6; j++ {
				addr[j] = p[8-j]
			}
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
				})
			}
			p = p[24+dlen:]
		}
		return true
	}
	return false
}
