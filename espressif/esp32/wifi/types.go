// Package wifi drives the integrated 2.4 GHz IEEE 802.11b/g/n radio on
// Espressif ESP32-family SoCs (currently ESP32-C3) using a Go OS adapter over
// Espressif's Apache-2.0 radio, PHY, coexistence, and WPA supplicant libraries.
//
// Device implements device.NetDevice for station mode (and provides APDevice for
// SoftAP mode) so it can be passed directly to lwip.RegisterNetDevice for lwIP
// DHCP, TCP, UDP, DNS, and TLS networking.
package wifi

import (
	"errors"
	"fmt"
	"time"
)

// AuthMode identifies an IEEE 802.11 authentication and encryption mode.
// Values match ESP-IDF's wifi_auth_mode_t.
type AuthMode uint32

const (
	AuthOpen            AuthMode = 0
	AuthWEP             AuthMode = 1
	AuthWPAPSK          AuthMode = 2
	AuthWPA2PSK         AuthMode = 3
	AuthWPAWPA2PSK      AuthMode = 4
	AuthWPA2Enterprise  AuthMode = 5
	AuthWPA3PSK         AuthMode = 6
	AuthWPA2WPA3PSK     AuthMode = 7
	AuthWAPIPSK         AuthMode = 8
	AuthOWE             AuthMode = 9
	AuthWPA3EntSuiteB   AuthMode = 10
	AuthDPP             AuthMode = 13
	AuthWPA3Enterprise  AuthMode = 14
	AuthWPA2WPA3Ent     AuthMode = 15
	AuthWPAEnterprise   AuthMode = 16
)

func (a AuthMode) String() string {
	switch a {
	case AuthOpen:
		return "OPEN"
	case AuthWEP:
		return "WEP"
	case AuthWPAPSK:
		return "WPA-PSK"
	case AuthWPA2PSK:
		return "WPA2-PSK"
	case AuthWPAWPA2PSK:
		return "WPA/WPA2-PSK"
	case AuthWPA2Enterprise:
		return "WPA2-Enterprise"
	case AuthWPA3PSK:
		return "WPA3-PSK"
	case AuthWPA2WPA3PSK:
		return "WPA2/WPA3-PSK"
	case AuthWAPIPSK:
		return "WAPI-PSK"
	case AuthOWE:
		return "OWE"
	case AuthWPA3EntSuiteB:
		return "WPA3-SuiteB-192"
	case AuthDPP:
		return "DPP"
	case AuthWPA3Enterprise:
		return "WPA3-Enterprise"
	case AuthWPA2WPA3Ent:
		return "WPA2/WPA3-Enterprise"
	case AuthWPAEnterprise:
		return "WPA-Enterprise"
	default:
		return fmt.Sprintf("AuthMode(%d)", uint32(a))
	}
}

// SecondaryChannel indicates HT40 secondary channel placement.
type SecondaryChannel uint8

const (
	SecondaryChannelNone  SecondaryChannel = 0
	SecondaryChannelAbove SecondaryChannel = 1
	SecondaryChannelBelow SecondaryChannel = 2
)

// PowerSaveMode controls 802.11 station modem power saving.
type PowerSaveMode int32

const (
	PowerSaveNone     PowerSaveMode = 0
	PowerSaveMinModem PowerSaveMode = 1
	PowerSaveMaxModem PowerSaveMode = 2
)

// DisconnectReason reports the IEEE 802.11 or ESP-IDF reason code for a
// station disconnection.
type DisconnectReason uint16

const (
	ReasonUnspecified          DisconnectReason = 1
	ReasonAuthExpire           DisconnectReason = 2
	ReasonAuthLeave            DisconnectReason = 3
	ReasonAssocExpire          DisconnectReason = 4
	ReasonAssocTooMany         DisconnectReason = 5
	ReasonNotAuthed            DisconnectReason = 6
	ReasonNotAssoced           DisconnectReason = 7
	ReasonAssocLeave           DisconnectReason = 8
	ReasonMicFailure           DisconnectReason = 14
	Reason4WayHandshakeTimeout DisconnectReason = 15
	ReasonBeaconTimeout        DisconnectReason = 200
	ReasonNoAPFound            DisconnectReason = 201
	ReasonAuthFail             DisconnectReason = 202
	ReasonAssocFail            DisconnectReason = 203
	ReasonHandshakeTimeout     DisconnectReason = 204
	ReasonConnectionFail       DisconnectReason = 205
)

func (r DisconnectReason) String() string {
	switch r {
	case ReasonUnspecified:
		return "unspecified"
	case ReasonAuthExpire:
		return "auth-expired"
	case ReasonAuthLeave:
		return "auth-leave"
	case ReasonAssocExpire:
		return "assoc-expired"
	case ReasonAssocTooMany:
		return "assoc-too-many"
	case ReasonAssocLeave:
		return "assoc-leave"
	case ReasonMicFailure:
		return "mic-failure"
	case Reason4WayHandshakeTimeout:
		return "4way-handshake-timeout"
	case ReasonBeaconTimeout:
		return "beacon-timeout"
	case ReasonNoAPFound:
		return "no-ap-found"
	case ReasonAuthFail:
		return "auth-failed"
	case ReasonAssocFail:
		return "assoc-failed"
	case ReasonHandshakeTimeout:
		return "handshake-timeout"
	case ReasonConnectionFail:
		return "connection-failed"
	default:
		return fmt.Sprintf("reason(%d)", uint16(r))
	}
}

// ConnectError is returned when Connect fails due to an AP rejection, wrong
// password, or missing network.
type ConnectError struct {
	SSID   string
	BSSID  [6]byte
	Reason DisconnectReason
	RSSI   int8
}

func (e *ConnectError) Error() string {
	return fmt.Sprintf("esp32/wifi: connect %q failed: %s (rssi=%d dBm)", e.SSID, e.Reason, e.RSSI)
}

var (
	ErrAlreadyInitialized = errors.New("esp32/wifi: already initialized")
	ErrNotInitialized     = errors.New("esp32/wifi: not initialized")
	ErrInvalidSSID        = errors.New("esp32/wifi: invalid SSID (must be 1..32 bytes)")
	ErrInvalidPassword    = errors.New("esp32/wifi: invalid passphrase")
	ErrInvalidArg         = errors.New("esp32/wifi: invalid argument")
	ErrOutOfMemory        = errors.New("esp32/wifi: out of memory")
	ErrNotConnected       = errors.New("esp32/wifi: station not connected")
	ErrLinkDown           = errors.New("esp32/wifi: link is down")
	ErrScanInProgress     = errors.New("esp32/wifi: scan already in progress")
	ErrTimeout            = errors.New("esp32/wifi: operation timed out")
)

// Config tunes radio buffer allocation, regulatory domain, and TX power.
// Zero fields select sensible defaults for ESP32-C3 SRAM budgets.
type Config struct {
	StaticRxBuffers      int    // Default: 6 (~1.6 KB each)
	DynamicRxBuffers     int    // Default: 16
	DynamicTxBuffers     int    // Default: 16
	RxBAWindow           int    // Default: 6
	CountryCode          string // 2-char ISO country code; default: "01" (world safe)
	DisableIEEE80211d    bool   // Keep fixed country channels instead of adopting AP's 802.11d IE
	MaxTxPowerQuarterDBm int8   // [8..84] in 0.25 dBm units (e.g. 68 = 17 dBm); 0 keeps PHY default (20 dBm)
	Debug                bool   // Enable UART debug output from Wi-Fi/PHY libraries
}

// DefaultConfig returns the default controller configuration for ESP32-C3.
func DefaultConfig() Config {
	return Config{
		StaticRxBuffers:  6,
		DynamicRxBuffers: 16,
		DynamicTxBuffers: 16,
		RxBAWindow:       6,
		CountryCode:      "01",
	}
}

// ScanOptions configures an active or passive 802.11 scan.
// A nil *ScanOptions performs an active scan across all permitted 2.4 GHz channels.
type ScanOptions struct {
	SSID           string
	BSSID          *[6]byte
	Channel        uint8
	ShowHidden     bool
	Passive        bool
	ActiveMinDwell time.Duration
	ActiveMaxDwell time.Duration
	PassiveDwell   time.Duration
}

// ScanResult describes a discovered 802.11 access point.
type ScanResult struct {
	SSID             string
	BSSID            [6]byte
	Channel          uint8
	SecondaryChannel SecondaryChannel
	RSSI             int8
	AuthMode         AuthMode
	CountryCode      [2]byte
}

// StationConfig configures a Wi-Fi station association.
type StationConfig struct {
	SSID           string
	Passphrase     string
	Auth           AuthMode // Optional: defaults to AuthWPA2PSK when Passphrase != "", else AuthOpen
	HasExplicitAuth bool    // Set true when Auth == AuthOpen is intentional alongside a WEP/empty setup
	BSSID          *[6]byte
	Channel        uint8
	ListenInterval uint16
	MaxRetries     uint8
}

// ConnectedInfo describes an active station association.
type ConnectedInfo struct {
	SSID     string
	BSSID    [6]byte
	Channel  uint8
	AuthMode AuthMode
	AID      uint16
}

// APConfig configures the SoftAP interface.
type APConfig struct {
	SSID           string
	Passphrase     string   // Empty for open AP, or 8..63 chars for WPA2/WPA3
	Auth           AuthMode // Defaults to AuthWPA2PSK when Passphrase != "", else AuthOpen
	Channel        uint8    // Default: 1
	Hidden         bool
	MaxConnections uint8  // Default: 4 (max 10)
	BeaconInterval uint16 // Default: 100 TU (102.4 ms)
	DTIMPeriod     uint8  // Default: 2 (range 1..10)
	OnStationEvent func(mac [6]byte, aid uint8, joined bool)
}
