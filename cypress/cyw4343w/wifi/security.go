package wifi

// Security flag bits (whd_security_t). The low byte is the firmware "wsec"
// value.
const (
	wepEnabled        = 0x00000001
	tkipEnabled       = 0x00000002
	aesEnabled        = 0x00000004
	sharedEnabled     = 0x00008000
	wpaSecurity       = 0x00200000
	wpa2Security      = 0x00400000
	wpa2Sha256        = 0x00800000
	wpa3Security      = 0x01000000
	enterpriseEnabled = 0x02000000
	sha2561x          = 0x04000000
	suiteBSha384      = 0x08000000
	wpsEnabled        = 0x10000000
	ibssEnabled       = 0x20000000
	fbtEnabled        = 0x40000000
	wpa3Owe           = 0x80000000
)

// Security identifies a network's authentication and encryption scheme.
type Security uint32

const (
	SecurityOpen              Security = 0
	SecurityWEPPSK            Security = wepEnabled
	SecurityWEPShared         Security = wepEnabled | sharedEnabled
	SecurityWPATKIPPSK        Security = wpaSecurity | tkipEnabled
	SecurityWPAAESPSK         Security = wpaSecurity | aesEnabled
	SecurityWPAMixedPSK       Security = wpaSecurity | aesEnabled | tkipEnabled
	SecurityWPA2AESPSK        Security = wpa2Security | aesEnabled
	SecurityWPA2AESPSKSHA256  Security = wpa2Security | sha2561x | aesEnabled
	SecurityWPA2TKIPPSK       Security = wpa2Security | tkipEnabled
	SecurityWPA2MixedPSK      Security = wpa2Security | aesEnabled | tkipEnabled
	SecurityWPA2FBTPSK        Security = wpa2Security | aesEnabled | fbtEnabled
	SecurityWPA3SAE           Security = wpa3Security | aesEnabled
	SecurityWPA2WPAAESPSK     Security = wpa2Security | wpaSecurity | aesEnabled
	SecurityWPA2WPAMixedPSK   Security = wpa2Security | wpaSecurity | aesEnabled | tkipEnabled
	SecurityWPA3WPA2PSK       Security = wpa3Security | wpa2Security | aesEnabled
	SecurityWPATKIPEnterprise Security = enterpriseEnabled | wpaSecurity | tkipEnabled
	SecurityWPAAESEnterprise  Security = enterpriseEnabled | wpaSecurity | aesEnabled
	SecurityWPA2AESEnterprise Security = enterpriseEnabled | wpa2Security | aesEnabled
	SecurityWPA2MixedEnt      Security = enterpriseEnabled | wpa2Security | aesEnabled | tkipEnabled
	SecurityWPA3Enterprise    Security = enterpriseEnabled | wpa3Security | sha2561x | aesEnabled
	SecurityIBSSOpen          Security = ibssEnabled
	SecurityWPSSecure         Security = aesEnabled
	SecurityUnknown           Security = 0xFFFFFFFF
)

func (s Security) wsec() uint32 { return uint32(s) & 0xFF }

// IsPSK reports whether s uses a pre-shared key (WPA/WPA2/WPA3 personal).
func (s Security) IsPSK() bool {
	return s != SecurityUnknown && s&(wpaSecurity|wpa2Security|wpa3Security) != 0 && s&enterpriseEnabled == 0
}

func (s Security) String() string {
	switch s {
	case SecurityOpen:
		return "open"
	case SecurityWEPPSK:
		return "WEP"
	case SecurityWEPShared:
		return "WEP-shared"
	case SecurityWPATKIPPSK:
		return "WPA-TKIP"
	case SecurityWPAAESPSK:
		return "WPA-AES"
	case SecurityWPAMixedPSK:
		return "WPA-mixed"
	case SecurityWPA2AESPSK:
		return "WPA2-AES"
	case SecurityWPA2AESPSKSHA256:
		return "WPA2-AES-SHA256"
	case SecurityWPA2TKIPPSK:
		return "WPA2-TKIP"
	case SecurityWPA2MixedPSK:
		return "WPA2-mixed"
	case SecurityWPA2FBTPSK:
		return "WPA2-FT"
	case SecurityWPA3SAE:
		return "WPA3-SAE"
	case SecurityWPA2WPAAESPSK:
		return "WPA/WPA2-AES"
	case SecurityWPA2WPAMixedPSK:
		return "WPA/WPA2-mixed"
	case SecurityWPA3WPA2PSK:
		return "WPA2/WPA3"
	case SecurityUnknown:
		return "unknown"
	}
	if s&enterpriseEnabled != 0 {
		return "enterprise"
	}
	return "other"
}

// BSSType is the type of a basic service set.
type BSSType int32

const (
	BSSTypeInfrastructure BSSType = 0
	BSSTypeAdhoc          BSSType = 1
	BSSTypeAny            BSSType = 2
	BSSTypeMesh           BSSType = 3
	BSSTypeUnknown        BSSType = -1
)

// Band is an 802.11 radio band.
type Band uint32

const (
	Band5GHz   Band = 0
	Band2_4GHz Band = 1
	Band6GHz   Band = 2
)

// ScanType selects how a scan probes for networks.
type ScanType uint8

const (
	ScanTypeActive             ScanType = 0x00
	ScanTypePassive            ScanType = 0x01
	ScanTypeProhibitedChannels ScanType = 0x04
	ScanTypeNoBSSIDFilter      ScanType = 0x08
)

// Firmware WPA authentication modes (WLC_SET_WPA_AUTH).
const (
	wpaAuthDisabled       uint32 = 0x0000
	wpaAuthUnspecified    uint32 = 0x0002
	wpaAuthPsk            uint32 = 0x0004
	wpa2AuthUnspecified   uint32 = 0x0040
	wpa2AuthPsk           uint32 = 0x0080
	wpa2AuthFt            uint32 = 0x1000
	wpa2AuthPskSha256     uint32 = 0x8000
	wpa3AuthSaePsk        uint32 = 0x40000
	wlAuthOpenSystem      uint32 = 0
	wlAuthSae             uint32 = 3
	wlMfpNone             uint32 = 0
	wlMfpCapable          uint32 = 1
	wlMfpRequired         uint32 = 2
	wsecMinPskLen                = 8
	wsecMaxPskLen                = 64
	wsecMaxSaePasswordLen        = 128
)

// wsec_pmk_t flags.
const (
	wsecPassphrase uint16 = 0x01
)

// wsecPmkType mirrors wsec_pmk_t, the payload of WLC_SET_WSEC_PMK.
type wsecPmkType struct {
	keyLen uint16
	flags  uint16
	key    [64]byte
}
