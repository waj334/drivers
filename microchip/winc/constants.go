// Package winc drives Microchip ATWINC1500 Wi-Fi controllers over SPI,
// including raw Ethernet passthrough (bypass) mode implementing net.NetDevice.
package winc

// Mode selects the WINC firmware operating mode at boot.
type Mode uint8

const (
	// ModeEthernet boots the WINC firmware in Ethernet bypass (passthrough)
	// mode, disabling the on-chip TCP/IP stack so raw 802.3 Ethernet frames
	// are exchanged directly with the host net stack (net.NetDevice).
	// The zero value selects ModeEthernet.
	ModeEthernet Mode = 0

	// ModeNormal boots the WINC firmware with its internal IP stack enabled.
	ModeNormal Mode = 1
)

// GroupID identifies an M2M Host Interface (HIF) message group.
type GroupID uint8

const (
	GroupMain GroupID = iota
	GroupWIFI
	GroupIP
	GroupHIF
	GroupOTA
	GroupSSL
	GroupCrypto
	GroupSigma
	GroupInternal
	groupMax
)

// OpcodeID identifies an operation within a HIF message group.
type OpcodeID uint8

const (
	opcodeReqConfigPkt OpcodeID = 0x00
	opcodeReqDataPkt   OpcodeID = 0x80
)

// Configuration group Wi-Fi opcodes (M2M_CONFIG_CMD_BASE = 1).
const (
	OpcodeWifiReqRestart            OpcodeID = 1
	OpcodeWifiReqSetMACAddress      OpcodeID = 2
	OpcodeWifiReqCurrentRSSI        OpcodeID = 3
	OpcodeWifiRespCurrentRSSI       OpcodeID = 4
	OpcodeWifiReqGetConnInfo        OpcodeID = 5
	OpcodeWifiRespConnInfo          OpcodeID = 6
	OpcodeWifiReqSetDeviceName      OpcodeID = 7
	OpcodeWifiReqStartProvisionMode OpcodeID = 8
	OpcodeWifiRespProvisionInfo     OpcodeID = 9
	OpcodeWifiReqStopProvisionMode  OpcodeID = 10
	OpcodeWifiReqSetSysTime         OpcodeID = 11
	OpcodeWifiReqEnableSNTPClient   OpcodeID = 12
	OpcodeWifiReqDisableSNTPClient  OpcodeID = 13
	OpcodeWifiRespMemoryRecover     OpcodeID = 14
	OpcodeWifiReqCustInfoElement    OpcodeID = 15
	OpcodeWifiReqScan               OpcodeID = 16
	OpcodeWifiRespScanDone          OpcodeID = 17
	OpcodeWifiReqScanResult         OpcodeID = 18
	OpcodeWifiRespScanResult        OpcodeID = 19
	OpcodeWifiReqSetScanOption      OpcodeID = 20
	OpcodeWifiReqSetScanRegion      OpcodeID = 21
	OpcodeWifiReqSetPowerProfile    OpcodeID = 22
	OpcodeWifiReqSetTxPower         OpcodeID = 23
	OpcodeWifiReqSetBatteryVoltage  OpcodeID = 24
	OpcodeWifiReqSetEnableLogs      OpcodeID = 25
	OpcodeWifiReqGetSysTime         OpcodeID = 26
	OpcodeWifiRespGetSysTime        OpcodeID = 27
	OpcodeWifiReqSendEthernetPacket OpcodeID = 28
	OpcodeWifiRespEthernetRxPacket  OpcodeID = 29
	OpcodeWifiReqSetMACMcast        OpcodeID = 30
	OpcodeWifiReqGetPRNG            OpcodeID = 31
	OpcodeWifiRespGetPRNG           OpcodeID = 32
	OpcodeWifiReqScanSSIDList       OpcodeID = 33
	OpcodeWifiReqSetGains           OpcodeID = 34
	OpcodeWifiReqPassiveScan        OpcodeID = 35
	OpcodeWifiReqConfAutoRate       OpcodeID = 36
	OpcodeWifiReqConfigSNTP         OpcodeID = 37
	OpcodeWifiReqSetGainTableIdx    OpcodeID = 38
	OpcodeWifiReqRspDeleteAPID      OpcodeID = 39
)

// Station mode Wi-Fi opcodes (M2M_STA_CMD_BASE = 40).
const (
	OpcodeWifiReqConnect           OpcodeID = 40
	OpcodeWifiReqDefaultConnect    OpcodeID = 41
	OpcodeWifiRespDefaultConnect   OpcodeID = 42
	OpcodeWifiReqDisconnect        OpcodeID = 43
	OpcodeWifiRespConStateChanged  OpcodeID = 44
	OpcodeWifiReqSleep             OpcodeID = 45
	OpcodeWifiReqWPSScan           OpcodeID = 46
	OpcodeWifiReqWPS               OpcodeID = 47
	OpcodeWifiReqStartWPS          OpcodeID = 48
	OpcodeWifiReqDisableWPS        OpcodeID = 49
	OpcodeWifiReqDHCPConf          OpcodeID = 50
	OpcodeWifiRespIPConfigured     OpcodeID = 51
	OpcodeWifiRespIPConflict       OpcodeID = 52
	OpcodeWifiReqEnableMonitoring  OpcodeID = 53
	OpcodeWifiReqDisableMonitoring OpcodeID = 54
	OpcodeWifiRespWifiRxPacket     OpcodeID = 55
	OpcodeWifiReqSendWifiPacket    OpcodeID = 56
	OpcodeWifiReqLsnInt            OpcodeID = 57
	OpcodeWifiReqDoze              OpcodeID = 58
	OpcodeWifiReqConn              OpcodeID = 59
	OpcodeWifiIndConnParam         OpcodeID = 60
	OpcodeWifiReqDHCPFailure       OpcodeID = 61
)

// Soft-AP mode Wi-Fi opcodes (M2M_AP_CMD_BASE = 70).
const (
	OpcodeWifiReqEnableAP  OpcodeID = 70
	OpcodeWifiReqDisableAP OpcodeID = 71
	OpcodeWifiReqRestartAP OpcodeID = 72
)

// Security identifies the 802.11 authentication/encryption mode.
type Security uint8

const (
	SecurityInvalid Security = 0
	SecurityOpen    Security = 1
	SecurityWPAPSK  Security = 2
	SecurityWEP     Security = 3
	Security8021X   Security = 4
)

func (s Security) String() string {
	switch s {
	case SecurityOpen:
		return "OPEN"
	case SecurityWPAPSK:
		return "WPA/WPA2-PSK"
	case SecurityWEP:
		return "WEP"
	case Security8021X:
		return "WPA/WPA2-Enterprise"
	default:
		return "UNKNOWN"
	}
}

// Channel identifies a 2.4 GHz Wi-Fi RF channel.
type Channel uint8

const (
	Channel1   Channel = 1
	Channel2   Channel = 2
	Channel3   Channel = 3
	Channel4   Channel = 4
	Channel5   Channel = 5
	Channel6   Channel = 6
	Channel7   Channel = 7
	Channel8   Channel = 8
	Channel9   Channel = 9
	Channel10  Channel = 10
	Channel11  Channel = 11
	Channel12  Channel = 12
	Channel13  Channel = 13
	Channel14  Channel = 14
	ChannelAll Channel = 255
)

// CredentialOption controls whether connection credentials are stored in WINC flash.
type CredentialOption uint8

const (
	CredDontSave        CredentialOption = 0x00
	CredSaveUnencrypted CredentialOption = 0x01
	CredSaveEncrypted   CredentialOption = 0x02
)

const (
	credStoreFlag   = 0x01
	credEncryptFlag = 0x02
	connBSSIDFlag   = 0x01
)

// WifiState represents the current station association state.
type WifiState uint8

const (
	WifiStateDisconnected WifiState = 0
	WifiStateConnected    WifiState = 1
	WifiStateRoamed       WifiState = 2
	WifiStateUndefined    WifiState = 0xFF
)

// Connection error codes carried in M2M_WIFI_RESP_CON_STATE_CHANGED.
const (
	connErrScanFail       uint8 = 1
	connErrJoinFail       uint8 = 2
	connErrAuthFail       uint8 = 3
	connErrAssocFail      uint8 = 4
	connErrConnInProgress uint8 = 5
)

// Default-connect response status codes.
const (
	defaultConnInProgress   int8 = -23
	defaultConnFail         int8 = -22
	defaultConnScanMismatch int8 = -21
	defaultConnEmptyList    int8 = -20
)

// PowerSaveMode configures WINC sleep management.
type PowerSaveMode uint8

const (
	PowerSaveDisabled      PowerSaveMode = 0
	PowerSaveAutomatic     PowerSaveMode = 1
	PowerSaveHighAutomatic PowerSaveMode = 2
	PowerSaveDeepAutomatic PowerSaveMode = 3
	PowerSaveManual        PowerSaveMode = 4
)

// PowerProfile selects the WINC internal power profile.
type PowerProfile uint8

const (
	PowerProfileAuto PowerProfile = 1
	PowerProfileLow1 PowerProfile = 2
	PowerProfileLow2 PowerProfile = 3
	PowerProfileHigh PowerProfile = 4
)

// TxPowerLevel selects the WINC PA transmit power level.
type TxPowerLevel uint8

const (
	TxPowerHigh   TxPowerLevel = 1
	TxPowerMedium TxPowerLevel = 2
	TxPowerLow    TxPowerLevel = 3
)

// ScanRegion is a bitmask of allowed 2.4 GHz scan channels.
type ScanRegion uint16

const (
	ScanRegionNorthAmerica ScanRegion = 0x07FF // Channels 1-11
	ScanRegionEurope       ScanRegion = 0x1FFF // Channels 1-13
	ScanRegionAsia         ScanRegion = 0x3FFF // Channels 1-14
	ScanRegionAll          ScanRegion = 0x3FFF
)

// GPIO identifies a WINC SoC peripheral GPIO pin.
type GPIO uint8

const (
	GPIO3  GPIO = 3
	GPIO4  GPIO = 4
	GPIO5  GPIO = 5
	GPIO6  GPIO = 6
	GPIO15 GPIO = 15
	GPIO16 GPIO = 16
	GPIO18 GPIO = 18
)

// GPIODirection configures a WINC GPIO pin as input or output.
type GPIODirection uint8

const (
	GPIOInput  GPIODirection = 0
	GPIOOutput GPIODirection = 1
)

// Protocol & register constants.
const (
	MaxSSIDLength       = 32
	MaxPassphraseLength = 64
	MinPassphraseLength = 8
	MaxDeviceNameLength = 47

	EthernetHeaderLength = 14
	ethernetHeaderOffset = 34
	hifHeaderOffset      = 8
	ethernetDataOffset   = ethernetHeaderOffset - hifHeaderOffset // 26
	hifMaxPacketSize     = 1600 - 4                               // 1596
	MaxEthernetFrameSize = hifMaxPacketSize - ethernetHeaderOffset

	defaultPacketSize = 1024
	spiBusMaxBlock    = 2040

	nbit0  uint32 = 1 << 0
	nbit1  uint32 = 1 << 1
	nbit2  uint32 = 1 << 2
	nbit3  uint32 = 1 << 3
	nbit4  uint32 = 1 << 4
	nbit5  uint32 = 1 << 5
	nbit6  uint32 = 1 << 6
	nbit7  uint32 = 1 << 7
	nbit8  uint32 = 1 << 8
	nbit10 uint32 = 1 << 10
	nbit16 uint32 = 1 << 16
	nbit31 uint32 = 1 << 31

	haveUsePMUBit       = nbit1
	haveSleepClkRTCBit  = nbit2
	haveSleepClkXOBit   = nbit3
	haveExtPAInvTxRxBit = nbit4
	haveLegacyRFBit     = nbit5
	haveLogsDisabledBit = nbit6
	haveEthernetModeBit = nbit7
	haveReserved1Bit    = nbit8

	regWakeClock  uint32 = 0x0001
	regHostCort   uint32 = 0x000B
	regClocksEn   uint32 = 0x000F
	regCortHost   uint32 = 0x0010
	regChipID     uint32 = 0x1000
	regEfuseRead  uint32 = 0x1014
	regRevATE     uint32 = 0x1048
	regRcvCtrl3   uint32 = 0x106C
	regRcvCtrl0   uint32 = 0x1070
	regRcvCtrl2   uint32 = 0x1078
	regRcvCtrl1   uint32 = 0x1084
	regRcvCtrl5   uint32 = 0x1088
	regState      uint32 = 0x108C
	regBootReset  uint32 = 0x1118
	regRFRevID    uint32 = 0x13F4
	regGlbReset0  uint32 = 0x1400
	regPinMux0    uint32 = 0x1408
	regPullupCtrl uint32 = 0x142C
	regGPReg0     uint32 = 0x149C
	regGPReg1     uint32 = 0x14A0
	regIntrEnable uint32 = 0x1A00
	regSPIBase    uint32 = 0xE800
	regSPIProto   uint32 = 0xE824
	regGPIOOut    uint32 = 0x20100
	regGPIOIn     uint32 = 0x20104
	regGPIODir    uint32 = 0x20108
	regROMIntr    uint32 = 0x20300
	regRev        uint32 = 0x207AC
	regWaitHost   uint32 = 0x207BC
	regGPReg2     uint32 = 0xC0008
	regBootrom    uint32 = 0xC000C
	regRcvCtrl4   uint32 = 0x150400
	regAltChipID  uint32 = 0x3B0000

	ahbDataMemBase uint32 = 0x30000

	finishInitState uint32 = 0x02532636
	finishBootROM   uint32 = 0x10ADD09E
	startFirmware   uint32 = 0xEF522F61
	ateFWIsUpValue  uint32 = 0xD75DC1C3

	// Driver version handshake written to NMI_STATE_REG during boot (19.7.7 / min 19.3.0).
	driverVersionHandshake uint32 = 0x13301377

	rev2B0 uint32 = 0x2B0
	rev3A0 uint32 = 0x3A0
)
