package winc

import (
	"context"
	"encoding/binary"
	"time"
)

const (
	defaultJoinTimeout  = 15 * time.Second
	defaultScanTimeout  = 15 * time.Second
	defaultQueryTimeout = 2 * time.Second

	// Firmware 19.6.0 introduced M2M_WIFI_REQ_CONN and tstrM2MAPModeConfig.
	fwVersion1960 uint16 = (19 << 8) | (6 << 4) | 0
	fwVersion1950 uint16 = (19 << 8) | (5 << 4) | 0
)

// ConnectOptions configures a station connection attempt.
type ConnectOptions struct {
	SSID        string
	BSSID       [6]byte
	Channel     Channel // Zero defaults to ChannelAll (255).
	Security    Security
	Passphrase  string
	Key         []byte // Used when Passphrase is empty.
	Credentials CredentialOption
}

// ScanOptions tunes active or passive scanning.
type ScanOptions struct {
	Channel         Channel       // Zero defaults to ChannelAll.
	PassiveScanTime time.Duration // Non-zero performs a passive scan with this per-channel dwell.
}

// ScanSlotConfig tunes firmware scan slot timing (SetScanOptions).
type ScanSlotConfig struct {
	Slots         uint8 // Minimum 2; zero selects default (2).
	SlotTimeMs    uint8 // 10..250 ms; zero selects default (30).
	ProbesPerSlot uint8 // 1..2; zero selects default (2).
	RSSIThreshold int8  // -99..-1 dBm; zero selects -99.
}

// ScanResult describes one access point discovered by Scan.
type ScanResult struct {
	Index    uint8
	RSSI     int8
	Security Security
	Channel  Channel
	BSSID    [6]byte
	SSIDBuf  [MaxSSIDLength]byte
	SSIDLen  uint8
}

// SSIDBytes returns the SSID bytes backed by r.SSIDBuf without allocating.
func (r *ScanResult) SSIDBytes() []byte {
	return r.SSIDBuf[:r.SSIDLen]
}

// SSID returns the access point SSID as a string.
func (r ScanResult) SSID() string {
	return string(r.SSIDBuf[:r.SSIDLen])
}

// ConnectionInfo holds information about the currently associated AP or peer station.
type ConnectionInfo struct {
	SSIDBuf  [MaxSSIDLength]byte
	SSIDLen  uint8
	Security Security
	IP       [4]byte
	BSSID    [6]byte
	RSSI     int8
	Channel  Channel
}

// SSIDBytes returns the SSID bytes backed by c.SSIDBuf without allocating.
func (c *ConnectionInfo) SSIDBytes() []byte {
	return c.SSIDBuf[:c.SSIDLen]
}

// SSID returns the connected SSID as a string.
func (c ConnectionInfo) SSID() string {
	return string(c.SSIDBuf[:c.SSIDLen])
}

// SystemTime represents the UTC calendar time reported by WINC SNTP/RTC.
type SystemTime struct {
	Year   uint16
	Month  uint8
	Day    uint8
	Hour   uint8
	Minute uint8
	Second uint8
}

// Time converts SystemTime to a UTC time.Time.
func (s SystemTime) Time() time.Time {
	return time.Date(
		int(s.Year),
		time.Month(s.Month),
		int(s.Day),
		int(s.Hour),
		int(s.Minute),
		int(s.Second),
		0,
		time.UTC,
	)
}

// IPConfig holds IPv4 parameters reported in ModeNormal DHCP events.
type IPConfig struct {
	IP            [4]byte
	Gateway       [4]byte
	DNS           [4]byte
	SubnetMask    [4]byte
	DHCPLeaseSecs uint32
}

// APConfig configures WINC Soft-AP mode.
type APConfig struct {
	SSID       string
	Channel    Channel // 1..14; zero defaults to Channel1.
	Security   Security
	Hidden     bool
	WPAKey     string
	DHCPServer [4]byte // Defaults to 192.168.1.1 when zero (required by firmware even in Ethernet mode).
	Gateway    [4]byte // Defaults to DHCPServer when zero.
	DNS        [4]byte // Defaults to DHCPServer when zero.
	SubnetMask [4]byte // Defaults to 255.255.255.0 when zero.
}

// IPConfig returns the IPv4 configuration assigned by DHCP in ModeNormal and
// whether an address is currently configured.
func (d *Device[SPIT, PinT, CacheT]) IPConfig() (IPConfig, bool) {
	d.stateMutex.Lock()
	cfg := d.ipConfig
	ok := d.ipConfigured
	d.stateMutex.Unlock()
	return cfg, ok
}

// WaitForIP blocks until the WINC's on-chip DHCP client configures an IPv4
// address in ModeNormal, the station disconnects, or ctx expires.
func (d *Device[SPIT, PinT, CacheT]) WaitForIP(ctx context.Context) (IPConfig, error) {
	if d.mode != ModeNormal {
		return IPConfig{}, ErrNotNormalMode
	}
	deadline := time.Now().Add(defaultJoinTimeout)
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	for {
		d.stateMutex.Lock()
		cfg := d.ipConfig
		ok := d.ipConfigured
		st := d.wifiState
		d.stateMutex.Unlock()

		if ok {
			return cfg, nil
		}
		if st == WifiStateDisconnected {
			return IPConfig{}, ErrNotConnected
		}
		if ctx.Err() != nil {
			return IPConfig{}, ctx.Err()
		}
		if time.Now().After(deadline) {
			return IPConfig{}, ErrTimeout
		}
		d.service()
	}
}

// SetLinkCallback registers a function invoked when the Wi-Fi station link
// transitions up or down. The callback runs on the polling goroutine without
// driver locks held.
func (d *Device[SPIT, PinT, CacheT]) SetLinkCallback(fn func(up bool)) {
	d.stateMutex.Lock()
	d.linkCallback = fn
	d.stateMutex.Unlock()
}

// State returns the current Wi-Fi station state.
func (d *Device[SPIT, PinT, CacheT]) State() WifiState {
	d.stateMutex.Lock()
	st := d.wifiState
	d.stateMutex.Unlock()
	return st
}

// IsConnected reports whether the station interface is associated and keyed.
func (d *Device[SPIT, PinT, CacheT]) IsConnected() bool {
	return d.State() == WifiStateConnected || d.State() == WifiStateRoamed
}

// JoinWPA2 connects to a WPA/WPA2-PSK network and blocks until connected,
// rejected, or ctx expires.
func (d *Device[SPIT, PinT, CacheT]) JoinWPA2(ctx context.Context, ssid, passphrase string) error {
	return d.JoinWithOptions(ctx, ConnectOptions{
		SSID:       ssid,
		Security:   SecurityWPAPSK,
		Passphrase: passphrase,
	})
}

// Join connects the station interface to ssid and blocks until the link is up,
// the attempt fails, or ctx expires.
func (d *Device[SPIT, PinT, CacheT]) Join(ctx context.Context, ssid string, security Security, key []byte) error {
	return d.JoinWithOptions(ctx, ConnectOptions{
		SSID:     ssid,
		Security: security,
		Key:      key,
	})
}

// JoinWithOptions connects the station interface with extended options (BSSID
// pinning, channel selection, and credential flash persistence) and waits for
// completion.
func (d *Device[SPIT, PinT, CacheT]) JoinWithOptions(ctx context.Context, opts ConnectOptions) error {
	if err := d.StartConnect(opts); err != nil {
		return err
	}
	return d.waitForJoin(ctx)
}

// StartConnect sends the station connect command without blocking for association.
func (d *Device[SPIT, PinT, CacheT]) StartConnect(opts ConnectOptions) error {
	if len(opts.SSID) == 0 || len(opts.SSID) > MaxSSIDLength {
		return ErrInvalidSSID
	}

	sec := opts.Security
	if sec == SecurityInvalid {
		if len(opts.Passphrase) > 0 || len(opts.Key) > 0 {
			sec = SecurityWPAPSK
		} else {
			sec = SecurityOpen
		}
	}
	if sec != SecurityOpen && sec != SecurityWPAPSK {
		return ErrUnsupportedSecurity
	}

	keyLen := len(opts.Key)
	useStr := len(opts.Passphrase) > 0
	if useStr {
		keyLen = len(opts.Passphrase)
	}
	if sec == SecurityWPAPSK {
		if keyLen < MinPassphraseLength || keyLen > MaxPassphraseLength {
			return ErrInvalidKey
		}
		if keyLen == MaxPassphraseLength && !isValidHexKey(opts.Passphrase, opts.Key, useStr) {
			return ErrInvalidKey
		}
	}

	ch := opts.Channel
	if ch == 0 {
		ch = ChannelAll
	}
	if ch != ChannelAll && (ch < Channel1 || ch > Channel14) {
		return ErrBadArgument
	}

	d.stateMutex.Lock()
	d.joinDone = false
	d.connErr = 0
	d.joinActive = true
	d.ipConfigured = false
	d.ipConfig = IPConfig{}
	d.stateMutex.Unlock()

	useLegacy := d.fwInfo.FirmwareMajor != 0 && d.fwInfo.versionCode() < fwVersion1960

	d.ctrlMutex.Lock()
	var err error
	if useLegacy {
		err = d.sendLegacyConnectLocked(opts, sec, ch, keyLen, useStr)
	} else {
		err = d.sendExtConnectLocked(opts, sec, ch, keyLen, useStr)
	}
	d.ctrlMutex.Unlock()

	if err != nil {
		d.stateMutex.Lock()
		d.joinActive = false
		d.stateMutex.Unlock()
	}
	return err
}

func isValidHexKey(strKey string, byteKey []byte, useStr bool) bool {
	for i := 0; i < MaxPassphraseLength; i++ {
		var c byte
		if useStr {
			c = strKey[i]
		} else {
			c = byteKey[i]
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func (d *Device[SPIT, PinT, CacheT]) sendExtConnectLocked(
	opts ConnectOptions,
	sec Security,
	ch Channel,
	keyLen int,
	useStr bool,
) error {
	// tstrM2mWifiConnHdr (48 bytes) + optional tstrM2mWifiPsk (108 bytes).
	hdr := d.ctrlBuf[0:48]
	clear(hdr)

	credSize := uint16(44)
	opcode := OpcodeWifiReqConn
	var pskSlice []byte

	if sec == SecurityWPAPSK {
		credSize = 44 + 108
		opcode |= opcodeReqDataPkt
		psk := d.ctrlBuf[48:156]
		clear(psk)
		psk[0] = byte(keyLen)
		if useStr {
			copy(psk[1:65], opts.Passphrase)
		} else {
			copy(psk[1:65], opts.Key)
		}
		pskSlice = psk
	}

	var storeFlags byte
	switch opts.Credentials {
	case CredSaveEncrypted:
		storeFlags = credStoreFlag | credEncryptFlag
	case CredSaveUnencrypted:
		storeFlags = credStoreFlag
	}

	wireCh := byte(ChannelAll)
	if ch != ChannelAll {
		wireCh = byte(ch - 1)
	}

	binary.LittleEndian.PutUint16(hdr[0:2], credSize)
	hdr[2] = storeFlags
	hdr[3] = wireCh
	hdr[4] = byte(len(opts.SSID))
	copy(hdr[5:37], opts.SSID)
	if opts.BSSID != ([6]byte{}) {
		hdr[37] = connBSSIDFlag
		for i := 0; i < 6; i++ {
			hdr[38+i] = opts.BSSID[i]
		}
	}
	hdr[44] = byte(sec)

	return d.hifSend(GroupWIFI, opcode, hdr, pskSlice, 48)
}

func (d *Device[SPIT, PinT, CacheT]) sendLegacyConnectLocked(
	opts ConnectOptions,
	sec Security,
	ch Channel,
	keyLen int,
	useStr bool,
) error {
	// tstrM2mWifiConnect: strSec(68) + u16Ch(2) + au8SSID(33) + u8NoSaveCred(1) + pad(4) = 108 bytes.
	buf := d.ctrlBuf[:108]
	clear(buf)

	if sec == SecurityWPAPSK {
		if useStr {
			copy(buf[0:keyLen], opts.Passphrase)
		} else {
			copy(buf[0:keyLen], opts.Key)
		}
	}
	buf[65] = byte(sec)
	binary.LittleEndian.PutUint16(buf[68:70], uint16(ch))
	copy(buf[70:102], opts.SSID)
	if opts.Credentials == CredDontSave {
		buf[103] = 1
	}

	return d.hifSend(GroupWIFI, OpcodeWifiReqConnect, buf, nil, 0)
}

// ConnectDefault connects using credentials previously stored in WINC flash.
func (d *Device[SPIT, PinT, CacheT]) ConnectDefault(ctx context.Context) error {
	d.stateMutex.Lock()
	d.joinDone = false
	d.connErr = 0
	d.defaultConnDone = false
	d.defaultConnStatus = 0
	d.joinActive = true
	d.ipConfigured = false
	d.ipConfig = IPConfig{}
	d.stateMutex.Unlock()

	if err := d.hifSend(GroupWIFI, OpcodeWifiReqDefaultConnect, nil, nil, 0); err != nil {
		d.stateMutex.Lock()
		d.joinActive = false
		d.stateMutex.Unlock()
		return err
	}
	return d.waitForJoin(ctx)
}

func (d *Device[SPIT, PinT, CacheT]) waitForJoin(ctx context.Context) error {
	deadline := time.Now().Add(defaultJoinTimeout)
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}

	for {
		d.stateMutex.Lock()
		done := d.joinDone
		state := d.wifiState
		errCode := d.connErr
		defDone := d.defaultConnDone
		defStatus := d.defaultConnStatus
		d.stateMutex.Unlock()

		if done {
			if state == WifiStateConnected || state == WifiStateRoamed {
				return nil
			}
			return mapConnError(errCode)
		}
		if defDone && defStatus < 0 {
			return mapDefaultConnError(defStatus)
		}

		if ctx.Err() != nil {
			_ = d.Leave()
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			_ = d.Leave()
			return ErrTimeout
		}

		d.service()
	}
}

func mapConnError(code uint8) error {
	switch code {
	case connErrScanFail:
		return ErrScanFailed
	case connErrJoinFail:
		return ErrJoinFailed
	case connErrAuthFail:
		return ErrAuthFailed
	case connErrAssocFail:
		return ErrAssocFailed
	case connErrConnInProgress:
		return ErrJoinInProgress
	default:
		return ErrJoinFailed
	}
}

func mapDefaultConnError(status int8) error {
	switch status {
	case defaultConnInProgress:
		return ErrJoinInProgress
	case defaultConnScanMismatch:
		return ErrSavedNetNotFound
	case defaultConnEmptyList:
		return ErrNoSavedNetworks
	default:
		return ErrJoinFailed
	}
}

// Leave disconnects the station interface from the current AP.
func (d *Device[SPIT, PinT, CacheT]) Leave() error {
	return d.Disconnect()
}

// Disconnect disconnects the station interface from the current AP.
func (d *Device[SPIT, PinT, CacheT]) Disconnect() error {
	return d.hifSend(GroupWIFI, OpcodeWifiReqDisconnect, nil, nil, 0)
}

// Scan scans for access points and invokes fn for each discovered BSS on the
// calling goroutine with zero heap allocations. The ScanResult pointer is
// reused across callbacks; dereference *r if retaining a copy beyond fn.
func (d *Device[SPIT, PinT, CacheT]) Scan(ctx context.Context, opts *ScanOptions, fn func(*ScanResult)) error {
	if !d.scanMutex.TryLock() {
		return ErrScanInProgress
	}
	err := d.scanLocked(ctx, opts, fn)
	d.scanMutex.Unlock()
	return err
}

func (d *Device[SPIT, PinT, CacheT]) scanLocked(ctx context.Context, opts *ScanOptions, fn func(*ScanResult)) error {
	ch := ChannelAll
	var passiveMs uint16
	if opts != nil {
		if opts.Channel != 0 {
			ch = opts.Channel
		}
		if opts.PassiveScanTime > 0 {
			ms := opts.PassiveScanTime / time.Millisecond
			if ms > 0xFFFF {
				ms = 0xFFFF
			}
			passiveMs = uint16(ms)
		}
	}
	if ch != ChannelAll && (ch < Channel1 || ch > Channel14) {
		return ErrBadArgument
	}

	d.stateMutex.Lock()
	if d.scanInProgress {
		d.stateMutex.Unlock()
		return ErrScanInProgress
	}
	d.scanInProgress = true
	d.scanDone = false
	d.scanCount = 0
	d.scanState = 0
	d.stateMutex.Unlock()

	// tstrM2MScan: u8ChNum(1), rsvd(1), u16PassiveScanTime(2).
	opcode := OpcodeWifiReqScan
	if passiveMs > 0 {
		opcode = OpcodeWifiReqPassiveScan
	}

	d.ctrlMutex.Lock()
	req := d.ctrlBuf[:4]
	req[0] = byte(ch)
	req[1] = 0
	binary.LittleEndian.PutUint16(req[2:4], passiveMs)
	err := d.hifSend(GroupWIFI, opcode, req, nil, 0)
	d.ctrlMutex.Unlock()

	if err != nil {
		d.clearScanInProgress()
		return err
	}

	deadline := time.Now().Add(defaultScanTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}

	var count uint8
	for {
		d.stateMutex.Lock()
		done := d.scanDone
		cnt := d.scanCount
		st := d.scanState
		d.stateMutex.Unlock()

		if done {
			if st != 0 {
				d.clearScanInProgress()
				return ErrScanFailed
			}
			count = cnt
			break
		}
		if ctx.Err() != nil {
			d.clearScanInProgress()
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			d.clearScanInProgress()
			return ErrTimeout
		}
		d.service()
	}

	for idx := uint8(0); idx < count; idx++ {
		d.stateMutex.Lock()
		d.scanResReady = false
		d.stateMutex.Unlock()

		// tstrM2mReqScanResult: u8Index(1), pad[3].
		d.ctrlMutex.Lock()
		r := d.ctrlBuf[:4]
		r[0] = idx
		r[1] = 0
		r[2] = 0
		r[3] = 0
		err = d.hifSend(GroupWIFI, OpcodeWifiReqScanResult, r, nil, 0)
		d.ctrlMutex.Unlock()
		if err != nil {
			d.clearScanInProgress()
			return err
		}

		for {
			d.stateMutex.Lock()
			ready := d.scanResReady
			if ready {
				d.scanCbRes = d.scanRes
			}
			d.stateMutex.Unlock()

			if ready {
				if fn != nil {
					fn(&d.scanCbRes)
				}
				break
			}
			if ctx.Err() != nil {
				d.clearScanInProgress()
				return ctx.Err()
			}
			if time.Now().After(deadline) {
				d.clearScanInProgress()
				return ErrTimeout
			}
			d.service()
		}
	}

	d.clearScanInProgress()
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) clearScanInProgress() {
	d.stateMutex.Lock()
	d.scanInProgress = false
	d.stateMutex.Unlock()
}

// ScanNetworks performs a scan and returns one entry per unique BSSID, keeping
// the strongest RSSI observed for each.
func (d *Device[SPIT, PinT, CacheT]) ScanNetworks(ctx context.Context, opts *ScanOptions) ([]ScanResult, error) {
	var results []ScanResult
	err := d.Scan(ctx, opts, func(r *ScanResult) {
		for i := range results {
			if results[i].BSSID == r.BSSID {
				if r.RSSI > results[i].RSSI {
					results[i] = *r
				}
				return
			}
		}
		results = append(results, *r)
	})
	return results, err
}

// SetScanOptions configures firmware scan slot count, dwell time, probe count, and RSSI threshold.
func (d *Device[SPIT, PinT, CacheT]) SetScanOptions(cfg ScanSlotConfig) error {
	if cfg.Slots == 0 {
		cfg.Slots = 2
	}
	if cfg.SlotTimeMs == 0 {
		cfg.SlotTimeMs = 30
	}
	if cfg.ProbesPerSlot == 0 {
		cfg.ProbesPerSlot = 2
	}
	if cfg.RSSIThreshold == 0 {
		cfg.RSSIThreshold = -99
	}
	if cfg.Slots < 1 || cfg.SlotTimeMs < 10 || cfg.SlotTimeMs > 250 || cfg.ProbesPerSlot == 0 || cfg.ProbesPerSlot > 2 || cfg.RSSIThreshold < -99 || cfg.RSSIThreshold >= 0 {
		return ErrBadArgument
	}

	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	b[0] = cfg.Slots
	b[1] = cfg.SlotTimeMs
	b[2] = cfg.ProbesPerSlot
	b[3] = byte(cfg.RSSIThreshold)
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetScanOption, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SetScanRegion restricts scanning to the channels allowed in region.
func (d *Device[SPIT, PinT, CacheT]) SetScanRegion(region ScanRegion) error {
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	binary.LittleEndian.PutUint16(b[0:2], uint16(region))
	b[2] = 0
	b[3] = 0
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetScanRegion, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// RSSI queries the RSSI (in dBm) of the currently associated AP.
func (d *Device[SPIT, PinT, CacheT]) RSSI() (int8, error) {
	if !d.IsConnected() {
		return 0, ErrNotConnected
	}

	d.stateMutex.Lock()
	d.rssiReady = false
	d.stateMutex.Unlock()

	if err := d.hifSend(GroupWIFI, OpcodeWifiReqCurrentRSSI, nil, nil, 0); err != nil {
		return 0, err
	}

	deadline := time.Now().Add(defaultQueryTimeout)
	for {
		d.stateMutex.Lock()
		ready := d.rssiReady
		val := d.rssiVal
		d.stateMutex.Unlock()

		if ready {
			return val, nil
		}
		if time.Now().After(deadline) {
			return 0, ErrTimeout
		}
		d.service()
	}
}

// ConnectionInfo queries details of the current Wi-Fi connection.
func (d *Device[SPIT, PinT, CacheT]) ConnectionInfo() (ConnectionInfo, error) {
	d.stateMutex.Lock()
	d.connInfoReady = false
	d.stateMutex.Unlock()

	if err := d.hifSend(GroupWIFI, OpcodeWifiReqGetConnInfo, nil, nil, 0); err != nil {
		return ConnectionInfo{}, err
	}

	deadline := time.Now().Add(defaultQueryTimeout)
	for {
		d.stateMutex.Lock()
		ready := d.connInfoReady
		info := d.connInfo
		d.stateMutex.Unlock()

		if ready {
			return info, nil
		}
		if time.Now().After(deadline) {
			return ConnectionInfo{}, ErrTimeout
		}
		d.service()
	}
}

// EnableAP starts WINC Soft-AP mode with cfg.
func (d *Device[SPIT, PinT, CacheT]) EnableAP(cfg APConfig) error {
	if len(cfg.SSID) == 0 || len(cfg.SSID) > MaxSSIDLength {
		return ErrInvalidSSID
	}
	ch := cfg.Channel
	if ch == 0 {
		ch = Channel1
	}
	if ch < Channel1 || ch > Channel14 {
		return ErrBadArgument
	}
	sec := cfg.Security
	if sec == SecurityInvalid {
		if len(cfg.WPAKey) > 0 {
			sec = SecurityWPAPSK
		} else {
			sec = SecurityOpen
		}
	}
	if sec != SecurityOpen && sec != SecurityWPAPSK {
		return ErrUnsupportedSecurity
	}
	if sec == SecurityWPAPSK && (len(cfg.WPAKey) < MinPassphraseLength || len(cfg.WPAKey) > MaxPassphraseLength) {
		return ErrInvalidKey
	}

	dhcpIP := cfg.DHCPServer
	if dhcpIP == ([4]byte{}) {
		dhcpIP = [4]byte{192, 168, 1, 1}
	}
	gw := cfg.Gateway
	if gw == ([4]byte{}) {
		gw = dhcpIP
	}
	dns := cfg.DNS
	if dns == ([4]byte{}) {
		dns = dhcpIP
	}
	mask := cfg.SubnetMask
	if mask == ([4]byte{}) {
		mask = [4]byte{255, 255, 255, 0}
	}

	// Build tstrM2MAPModeConfig (148 bytes: 136-byte tstrM2MAPConfig + 12-byte tstrM2MAPConfigExt).
	d.ctrlMutex.Lock()
	buf := d.ctrlBuf[:148]
	clear(buf)

	copy(buf[0:MaxSSIDLength], cfg.SSID)
	buf[33] = byte(ch)
	buf[34] = 0 // WEP key index
	if sec == SecurityWPAPSK {
		buf[35] = byte(len(cfg.WPAKey))
	}
	buf[63] = byte(sec)
	if cfg.Hidden {
		buf[64] = 1
	}
	for i := 0; i < 4; i++ {
		buf[65+i] = dhcpIP[i]
	}
	if sec == SecurityWPAPSK {
		copy(buf[69:133], cfg.WPAKey)
	}
	// tstrM2MAPConfigExt: au8DefRouterIP[4] (136..139), au8DNSServerIP[4] (140..143), au8SubnetMask[4] (144..147).
	for i := 0; i < 4; i++ {
		buf[136+i] = gw[i]
		buf[140+i] = dns[i]
		buf[144+i] = mask[i]
	}

	var err error
	if d.fwInfo.FirmwareMajor != 0 && d.fwInfo.versionCode() < fwVersion1960 {
		err = d.hifSend(GroupWIFI, OpcodeWifiReqEnableAP, buf[:136], nil, 0)
	} else {
		err = d.hifSend(GroupWIFI, OpcodeWifiReqEnableAP|opcodeReqDataPkt, nil, buf, 0)
	}
	d.ctrlMutex.Unlock()

	if err == nil {
		d.stateMutex.Lock()
		d.apEnabled = true
		d.stateMutex.Unlock()
	}
	return err
}

// DisableAP stops WINC Soft-AP mode.
func (d *Device[SPIT, PinT, CacheT]) DisableAP() error {
	if err := d.hifSend(GroupWIFI, OpcodeWifiReqDisableAP, nil, nil, 0); err != nil {
		return err
	}
	d.stateMutex.Lock()
	d.apEnabled = false
	d.stateMutex.Unlock()
	return nil
}

// SetSleepMode configures WINC power-save mode and DTIM broadcast wake behavior.
func (d *Device[SPIT, PinT, CacheT]) SetSleepMode(mode PowerSaveMode, broadcast bool) error {
	// tstrM2mPsType: u8PsType(1), u8BcastEn(1), pad[2].
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	b[0] = byte(mode)
	if broadcast {
		b[1] = 1
	} else {
		b[1] = 0
	}
	b[2] = 0
	b[3] = 0
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSleep, b, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		return err
	}

	d.hifMutex.Lock()
	d.sleepMode = mode
	d.hifMutex.Unlock()
	return nil
}

// SleepMode returns the currently configured WINC power-save mode.
func (d *Device[SPIT, PinT, CacheT]) SleepMode() PowerSaveMode {
	d.hifMutex.Lock()
	m := d.sleepMode
	d.hifMutex.Unlock()
	return m
}

// RequestSleep requests a manual doze period (valid when SleepMode is PowerSaveManual).
func (d *Device[SPIT, PinT, CacheT]) RequestSleep(dur time.Duration) error {
	if d.SleepMode() != PowerSaveManual {
		return nil
	}
	ms := uint32(dur / time.Millisecond)
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	binary.LittleEndian.PutUint32(b, ms)
	err := d.hifSend(GroupWIFI, OpcodeWifiReqDoze, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SetListenInterval sets the station beacon listen interval (in beacon periods).
func (d *Device[SPIT, PinT, CacheT]) SetListenInterval(beacons uint16) error {
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	binary.LittleEndian.PutUint16(b[0:2], beacons)
	b[2] = 0
	b[3] = 0
	err := d.hifSend(GroupWIFI, OpcodeWifiReqLsnInt, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SetPowerProfile configures the WINC internal power profile.
func (d *Device[SPIT, PinT, CacheT]) SetPowerProfile(profile PowerProfile) error {
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	b[0] = byte(profile)
	b[1] = 0
	b[2] = 0
	b[3] = 0
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetPowerProfile, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SetTxPower configures the WINC PA transmit power level.
func (d *Device[SPIT, PinT, CacheT]) SetTxPower(level TxPowerLevel) error {
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	b[0] = byte(level)
	b[1] = 0
	b[2] = 0
	b[3] = 0
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetTxPower, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// EnableFirmwareLogs enables or disables WINC UART firmware debug logs at runtime.
func (d *Device[SPIT, PinT, CacheT]) EnableFirmwareLogs(enable bool) error {
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:4]
	clear(b)
	if enable {
		b[0] = 1
	}
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetEnableLogs, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SetDeviceName sets the WINC device name (up to 47 bytes).
func (d *Device[SPIT, PinT, CacheT]) SetDeviceName(name string) error {
	if len(name) > MaxDeviceNameLength {
		name = name[:MaxDeviceNameLength]
	}
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:48]
	clear(b)
	copy(b, name)
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetDeviceName, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SystemTime queries the current UTC time from the WINC RTC/SNTP subsystem.
func (d *Device[SPIT, PinT, CacheT]) SystemTime() (SystemTime, error) {
	d.stateMutex.Lock()
	d.sysTimeReady = false
	d.stateMutex.Unlock()

	if err := d.hifSend(GroupWIFI, OpcodeWifiReqGetSysTime, nil, nil, 0); err != nil {
		return SystemTime{}, err
	}

	deadline := time.Now().Add(defaultQueryTimeout)
	for {
		d.stateMutex.Lock()
		ready := d.sysTimeReady
		tm := d.sysTime
		d.stateMutex.Unlock()

		if ready {
			return tm, nil
		}
		if time.Now().After(deadline) {
			return SystemTime{}, ErrTimeout
		}
		d.service()
	}
}

// SetSystemTime sets the WINC time using seconds elapsed since 1900-01-01 UTC (NTP epoch).
func (d *Device[SPIT, PinT, CacheT]) SetSystemTime(ntpSeconds uint32) error {
	// Firmware reads a 4-byte uint32 NTP timestamp padded to sizeof(tstrSystemTime) = 8 bytes.
	d.ctrlMutex.Lock()
	b := d.ctrlBuf[:8]
	clear(b)
	binary.LittleEndian.PutUint32(b[0:4], ntpSeconds)
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetSysTime, b, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}

// SetGPIODirection configures a WINC SoC GPIO pin as input or output.
func (d *Device[SPIT, PinT, CacheT]) SetGPIODirection(gpio GPIO, dir GPIODirection) error {
	d.hifMutex.Lock()
	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return err
	}
	val, err := d.readRegister(regGPIODir)
	if err == nil {
		if dir == GPIOOutput {
			val |= uint32(1) << gpio
		} else {
			val &^= uint32(1) << gpio
		}
		err = d.writeRegister(regGPIODir, val)
	}
	_ = d.chipSleepLocked()
	d.hifMutex.Unlock()
	return err
}

// SetGPIO drives a WINC SoC GPIO output pin high or low.
func (d *Device[SPIT, PinT, CacheT]) SetGPIO(gpio GPIO, high bool) error {
	d.hifMutex.Lock()
	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return err
	}
	val, err := d.readRegister(regGPIOOut)
	if err == nil {
		if high {
			val |= uint32(1) << gpio
		} else {
			val &^= uint32(1) << gpio
		}
		err = d.writeRegister(regGPIOOut, val)
	}
	_ = d.chipSleepLocked()
	d.hifMutex.Unlock()
	return err
}

// GetGPIO reads the input level of a WINC SoC GPIO pin.
func (d *Device[SPIT, PinT, CacheT]) GetGPIO(gpio GPIO) (bool, error) {
	d.hifMutex.Lock()
	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return false, err
	}
	val, err := d.readRegister(regGPIOIn)
	_ = d.chipSleepLocked()
	d.hifMutex.Unlock()
	if err != nil {
		return false, err
	}
	return (val>>gpio)&1 != 0, nil
}

// SetGPIOPullup enables or disables internal pull-up resistors on the WINC GPIO bitmask.
func (d *Device[SPIT, PinT, CacheT]) SetGPIOPullup(pinMask uint32, enable bool) error {
	d.hifMutex.Lock()
	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return err
	}
	val, err := d.readRegister(regPullupCtrl)
	if err == nil {
		if enable {
			val &^= pinMask
		} else {
			val |= pinMask
		}
		err = d.writeRegister(regPullupCtrl, val)
	}
	_ = d.chipSleepLocked()
	d.hifMutex.Unlock()
	return err
}

// handleWifiPacketLocked dispatches incoming GroupWIFI HIF messages without heap allocation.
func (d *Device[SPIT, PinT, CacheT]) handleWifiPacketLocked(
	opcode OpcodeID,
	size uint16,
	addr uint32,
) error {
	switch opcode {
	case OpcodeWifiRespEthernetRxPacket:
		return d.handleEthernetRxLocked(addr)

	case OpcodeWifiRespConStateChanged:
		// tstrM2mWifiStateChanged: u8CurrState(1), u8ErrCode(1), pad[2].
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		newState := WifiState(buf[0])
		errCode := buf[1]

		d.stateMutex.Lock()
		wasUp := d.wifiState == WifiStateConnected || d.wifiState == WifiStateRoamed
		nowUp := newState == WifiStateConnected || newState == WifiStateRoamed
		d.wifiState = newState
		d.connErr = errCode
		if !nowUp {
			d.ipConfigured = false
			d.ipConfig = IPConfig{}
		}
		if d.joinActive {
			d.joinDone = true
			if !nowUp {
				d.joinActive = false
			}
		}
		if wasUp != nowUp && d.linkCallback != nil {
			d.pollCb.hasLink = true
			d.pollCb.linkUp = nowUp
			d.pollCb.linkCb = d.linkCallback
		}
		d.stateMutex.Unlock()
		if wasUp && !nowUp {
			d.onWifiDisconnected()
			d.pollCb.notifyNet = true
		}
		return nil

	case OpcodeWifiRespDefaultConnect:
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		d.defaultConnStatus = int8(buf[0])
		d.defaultConnDone = true
		if d.defaultConnStatus < 0 {
			d.joinActive = false
		}
		d.stateMutex.Unlock()
		return nil

	case OpcodeWifiRespScanDone:
		// tstrM2mScanDone: u8NumofCh(1), s8ScanState(1), pad[2].
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		d.scanCount = buf[0]
		d.scanState = int8(buf[1])
		d.scanDone = true
		d.stateMutex.Unlock()
		return nil

	case OpcodeWifiRespScanResult:
		// tstrM2mWifiscanResult: index(1), rssi(1), auth(1), ch(1), bssid[6](4..9), ssid[33](10..42), pad(1) = 44 bytes.
		buf := d.rxScratch[:44]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		d.scanRes.Index = buf[0]
		d.scanRes.RSSI = int8(buf[1])
		d.scanRes.Security = Security(buf[2])
		d.scanRes.Channel = Channel(buf[3])
		for i := 0; i < 6; i++ {
			d.scanRes.BSSID[i] = buf[4+i]
		}
		clear(d.scanRes.SSIDBuf[:])
		d.scanRes.SSIDLen = copyCString(d.scanRes.SSIDBuf[:], buf[10:43])
		d.scanResReady = true
		d.stateMutex.Unlock()
		return nil

	case OpcodeWifiRespCurrentRSSI:
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		d.rssiVal = int8(buf[0])
		d.rssiReady = true
		d.stateMutex.Unlock()
		return nil

	case OpcodeWifiRespConnInfo:
		// tstrM2MConnInfo: ssid[33], sec(1), ip[4](34..37), mac[6](38..43), rssi(44), ch(45), pad[2] = 48 bytes.
		buf := d.rxScratch[:48]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		clear(d.connInfo.SSIDBuf[:])
		d.connInfo.SSIDLen = copyCString(d.connInfo.SSIDBuf[:], buf[0:33])
		d.connInfo.Security = Security(buf[33])
		for i := 0; i < 4; i++ {
			d.connInfo.IP[i] = buf[34+i]
		}
		for i := 0; i < 6; i++ {
			d.connInfo.BSSID[i] = buf[38+i]
		}
		d.connInfo.RSSI = int8(buf[44])
		d.connInfo.Channel = Channel(buf[45])
		d.connInfoReady = true
		d.stateMutex.Unlock()
		return nil

	case OpcodeWifiRespGetSysTime:
		// tstrSystemTime: u16Year(2), u8Month(1), u8Day(1), u8Hour(1), u8Minute(1), u8Second(1), pad(1) = 8 bytes.
		buf := d.rxScratch[:8]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		d.sysTime.Year = binary.LittleEndian.Uint16(buf[0:2])
		d.sysTime.Month = buf[2]
		d.sysTime.Day = buf[3]
		d.sysTime.Hour = buf[4]
		d.sysTime.Minute = buf[5]
		d.sysTime.Second = buf[6]
		d.sysTimeReady = true
		d.stateMutex.Unlock()
		return nil

	case OpcodeWifiReqDHCPConf:
		// tstrM2MIPConfig: u32StaticIP(4), u32Gateway(4), u32DNS(4), u32SubnetMask(4), u32DhcpLeaseTime(4) = 20 bytes
		// (16 bytes on firmware < 19.5.0).
		rxSz := 20
		if d.fwInfo.FirmwareMajor != 0 && d.fwInfo.versionCode() < fwVersion1950 {
			rxSz = 16
		}
		if int(size) < rxSz {
			rxSz = int(size)
		}
		if rxSz < 16 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:rxSz]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.stateMutex.Lock()
		for i := 0; i < 4; i++ {
			d.ipConfig.IP[i] = buf[i]
			d.ipConfig.Gateway[i] = buf[4+i]
			d.ipConfig.DNS[i] = buf[8+i]
			d.ipConfig.SubnetMask[i] = buf[12+i]
		}
		if rxSz >= 20 {
			d.ipConfig.DHCPLeaseSecs = binary.LittleEndian.Uint32(buf[16:20])
		} else {
			d.ipConfig.DHCPLeaseSecs = 0
		}
		d.ipConfigured = true
		d.stateMutex.Unlock()
		d.pollCb.notifyNet = true
		return nil

	default:
		return d.setRxDoneLocked()
	}
}

func copyCString(dst, src []byte) uint8 {
	n := 0
	limit := len(dst)
	if len(src) < limit {
		limit = len(src)
	}
	for n < limit && src[n] != 0 {
		dst[n] = src[n]
		n++
	}
	return uint8(n)
}
