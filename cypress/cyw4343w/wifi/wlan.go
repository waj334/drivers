package wifi

import (
	"context"
	"encoding/binary"
	"strings"
	"time"
	"unsafe"
)

const (
	// Overall join attempt timeout (full scan + PSK-to-PMK + firmware join
	// timer), as used by WHD.
	defaultJoinTimeout = 9 * time.Second

	// EAPOL key packet timeout; without it supplicant failures are not reported.
	defaultEapolKeyTimeout = 2500

	gmodeAuto = 1

	ssidLength = 32
)

// Join status flags (per bsscfg), matching WHD's JOIN_* bits.
const (
	joinAuthenticated    = 0x001
	joinLinkReady        = 0x002
	joinSecurityComplete = 0x004
	joinSSIDSet          = 0x008
	joinNoNetworks       = 0x010
	joinEapolM1Timeout   = 0x020
	joinEapolM3Timeout   = 0x040
	joinEapolG1Timeout   = 0x080
	joinEapolFailure     = 0x100

	joinSecurityFlagsMask = joinSecurityComplete | joinEapolM1Timeout | joinEapolM3Timeout |
		joinEapolG1Timeout | joinEapolFailure
)

// joinEvents are the firmware events the station interface tracks.
var joinEvents = [...]uint32{
	wlcESetSsid, wlcELink, wlcEAuth, wlcEDeauthInd, wlcEDisassocInd, wlcEPskSup, wlcECsaCompleteInd,
}

// StartOptions configures Start.
type StartOptions struct {
	// Country is the two letter ISO country code, or "XX" for worldwide. When
	// empty the country from NVRAM is used.
	Country string
	// CountryRevision selects the regulatory revision; 0 lets the firmware
	// choose (-1).
	CountryRevision int32
	// DisableAPSTA keeps the firmware out of concurrent AP+STA mode. AP mode on
	// the secondary interface requires APSTA.
	DisableAPSTA bool
	// PowerSave enables PM2 power save with the default 200 ms return-to-sleep
	// delay once the radio is up, like WHD does by default.
	PowerSave bool
}

// Start brings the WLAN function up after Initialize: it loads the CLM blob,
// configures the bus protocol, APSTA mode and country, and sends WLC_UP.
func (c *Cyw4343w[HostT, CacheT]) Start(opts StartOptions) error {
	if c.wlanUp {
		return nil
	}

	if !c.clmLoaded {
		if err := c.LoadClm(); err != nil {
			return err
		}
	}

	c.readFirmwareCapabilities()

	// Turn off SDPCM TX glomming; the driver sends one frame per transfer.
	if err := c.setIovarU32(staInterface, IovarStrTxGlom, 0); err != nil && !IsUnsupported(err) {
		return err
	}

	apsta := uint32(1)
	if opts.DisableAPSTA {
		apsta = 0
	}
	if err := c.setIovarU32(staInterface, IovarStrApsta, apsta); err != nil && !IsUnsupported(err) {
		return err
	}
	c.apstaEnabled = apsta == 1

	if opts.Country != "" {
		if err := c.SetCountry(opts.Country, opts.CountryRevision); err != nil {
			return err
		}
	}

	// Start with an empty event mask. Setting the country takes time to
	// process in firmware, so retry a few times.
	var err error
	for i := 0; i < 5; i++ {
		if err = c.enableEvents(staInterface); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		return err
	}

	if err = c.Up(); err != nil {
		return err
	}

	if err = c.setIoctlU32(staInterface, wlcSetGmode, gmodeAuto); err != nil {
		return err
	}

	if opts.PowerSave {
		if err = c.EnablePowerSaveWithThroughput(200 * time.Millisecond); err != nil {
			return err
		}
	}

	return nil
}

// Up sends WLC_UP to bring the radio up.
func (c *Cyw4343w[HostT, CacheT]) Up() error {
	if err := c.setIoctlBuffer(staInterface, wlcUp, nil); err != nil {
		return err
	}
	c.wlanUp = true
	return nil
}

// Down sends WLC_DOWN to bring the radio down.
func (c *Cyw4343w[HostT, CacheT]) Down() error {
	if !c.wlanUp {
		return ErrNotUp
	}
	if err := c.setIoctlBuffer(staInterface, wlcDown, nil); err != nil {
		return err
	}
	c.wlanUp = false
	return nil
}

// readFirmwareCapabilities caches the firmware "cap" string.
func (c *Cyw4343w[HostT, CacheT]) readFirmwareCapabilities() {
	resp, err := c.iovar(staInterface, IovarStrCap, false, nil, c.maxControlPayload())
	if err != nil {
		return
	}
	c.fwCaps = " " + cString(resp.Data) + " "
	resp.Close()
}

// HasCapability reports whether the firmware advertises the named capability
// (for example "sae", "ap", "sta", "wme").
func (c *Cyw4343w[HostT, CacheT]) HasCapability(name string) bool {
	return strings.Contains(c.fwCaps, " "+name+" ")
}

// Capabilities returns the raw firmware capability string.
func (c *Cyw4343w[HostT, CacheT]) Capabilities() string {
	return strings.TrimSpace(c.fwCaps)
}

func cString(b []byte) string {
	for i, ch := range b {
		if ch == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// MACAddress returns the 6-byte hardware MAC address of the station interface.
func (c *Cyw4343w[HostT, CacheT]) MACAddress() ([6]byte, error) {
	return c.macAddress(staInterface)
}

func (c *Cyw4343w[HostT, CacheT]) macAddress(iface uint32) ([6]byte, error) {
	var mac [6]byte
	resp, err := c.iovar(iface, IovarStrCurEtheraddr, false, nil, len(IovarStrCurEtheraddr)+1+6)
	if err != nil {
		return mac, err
	}
	copy(mac[:], resp.Data)
	resp.Close()
	return mac, nil
}

// SetMACAddress overrides the station MAC address. It must be called while the
// interface is not associated.
func (c *Cyw4343w[HostT, CacheT]) SetMACAddress(mac [6]byte) error {
	return c.setIovarBuffer(staInterface, IovarStrCurEtheraddr, mac[:])
}

// FirmwareVersion returns the WLAN firmware version string.
func (c *Cyw4343w[HostT, CacheT]) FirmwareVersion() (string, error) {
	return c.stringIovar(IovarStrVersion)
}

// CLMVersion returns the version string of the loaded CLM blob.
func (c *Cyw4343w[HostT, CacheT]) CLMVersion() (string, error) {
	return c.stringIovar(IovarStrClmver)
}

func (c *Cyw4343w[HostT, CacheT]) stringIovar(name string) (string, error) {
	resp, err := c.iovar(staInterface, name, false, nil, min(256, c.maxControlPayload()))
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(strings.ReplaceAll(cString(resp.Data), "\n", " "))
	resp.Close()
	return s, nil
}

// SetCountry sets the regulatory country code. rev 0 lets the firmware pick
// the revision configured in NVRAM.
func (c *Cyw4343w[HostT, CacheT]) SetCountry(code string, rev int32) error {
	if len(code) != 2 {
		return ErrBadArgument
	}
	if rev == 0 {
		rev = -1
	}
	// wl_country_t: country_abbrev[4], rev int32, ccode[4]
	var b [12]byte
	copy(b[0:4], code)
	binary.LittleEndian.PutUint32(b[4:], uint32(rev))
	copy(b[8:12], code)
	return c.setIovarBuffer(staInterface, IovarStrCountry, b[:])
}

// Country returns the current regulatory country code and revision.
func (c *Cyw4343w[HostT, CacheT]) Country() (string, int32, error) {
	resp, err := c.iovar(staInterface, IovarStrCountry, false, nil, len(IovarStrCountry)+1+12)
	if err != nil {
		return "", 0, err
	}
	defer resp.Close()
	if len(resp.Data) < 12 {
		return "", 0, errInvalidCommand
	}
	return cString(resp.Data[8:12]), int32(binary.LittleEndian.Uint32(resp.Data[4:])), nil
}

// JoinWPA2 connects to a WPA2-PSK (AES) protected network.
func (c *Cyw4343w[HostT, CacheT]) JoinWPA2(ctx context.Context, ssid string, passphrase string) error {
	if len(ssid) > ssidLength {
		return errSSIDTooLong
	}
	if len(passphrase) > wsecMaxPskLen {
		return errPassphraseTooLong
	}
	return c.Join(ctx, ssid, SecurityWPA2AESPSK, []byte(passphrase))
}

// Join connects the station interface to the network ssid. key is the
// passphrase (8-63 characters) or 64 hex digit PSK for WPA/WPA2, or the SAE
// password for WPA3; it is ignored for open networks. Join returns once the
// link is up and keyed, or fails when the attempt does not complete before the
// context deadline (9 seconds when ctx has none).
func (c *Cyw4343w[HostT, CacheT]) Join(ctx context.Context, ssid string, security Security, key []byte) error {
	if len(ssid) == 0 || len(ssid) > ssidLength {
		return ErrInvalidSSID
	}

	if err := c.prepareJoin(security, key); err != nil {
		c.endJoin(false)
		return err
	}

	// wlc_ssid_t
	var s [4 + ssidLength]byte
	binary.LittleEndian.PutUint32(s[0:], uint32(len(ssid)))
	copy(s[4:], ssid)
	if err := c.setIoctlBuffer(staInterface, wlcSetSsid, s[:]); err != nil {
		c.endJoin(false)
		return err
	}

	return c.waitForJoin(ctx)
}

// JoinSpecific connects to the access point described by ap (typically a scan
// result), pinning the BSSID and channel.
func (c *Cyw4343w[HostT, CacheT]) JoinSpecific(ctx context.Context, ap ScanResult, key []byte) error {
	if len(ap.SSID) == 0 || len(ap.SSID) > ssidLength {
		return ErrInvalidSSID
	}

	if err := c.prepareJoin(ap.Security, key); err != nil {
		c.endJoin(false)
		return err
	}

	// wl_extjoin_params_t
	var p [72]byte
	binary.LittleEndian.PutUint32(p[0:], uint32(len(ap.SSID)))
	copy(p[4:36], ap.SSID)
	p[36] = 0                                         // scan_type: active
	binary.LittleEndian.PutUint32(p[40:], 0xFFFFFFFF) // nprobes
	binary.LittleEndian.PutUint32(p[44:], 0xFFFFFFFF) // active_time
	binary.LittleEndian.PutUint32(p[48:], 0xFFFFFFFF) // passive_time
	binary.LittleEndian.PutUint32(p[52:], 0xFFFFFFFF) // home_time
	copy(p[56:62], ap.BSSID[:])
	if ap.Channel != 0 {
		binary.LittleEndian.PutUint32(p[64:], 1)
		binary.LittleEndian.PutUint16(p[68:], chanspec20(ap.Channel))
	}

	err := c.setIovarBuffer(staInterface, IovarStrJoin, p[:])
	if IsUnsupported(err) {
		// Older firmware: wl_join_params_t through WLC_SET_SSID.
		var j [52]byte
		copy(j[0:36], p[0:36])
		copy(j[36:42], ap.BSSID[:])
		if ap.Channel != 0 {
			binary.LittleEndian.PutUint32(j[44:], 1)
			binary.LittleEndian.PutUint16(j[48:], chanspec20(ap.Channel))
		}
		err = c.setIoctlBuffer(staInterface, wlcSetSsid, j[:])
	}
	if err != nil {
		c.endJoin(false)
		return err
	}

	return c.waitForJoin(ctx)
}

func validateKey(security Security, key []byte) error {
	switch {
	case security == SecurityOpen:
		return nil
	case security&wpa3Security != 0:
		if len(key) == 0 || len(key) > wsecMaxSaePasswordLen {
			return ErrInvalidKey
		}
		if security&wpa2Security != 0 && (len(key) < wsecMinPskLen || len(key) > wsecMaxPskLen) {
			return ErrInvalidKey
		}
	case security&(wpaSecurity|wpa2Security) != 0:
		if len(key) < wsecMinPskLen || len(key) > wsecMaxPskLen {
			return ErrInvalidKey
		}
	}
	return nil
}

// prepareJoin configures security for a join on the station interface (port of
// whd_wifi_prepare_join).
func (c *Cyw4343w[HostT, CacheT]) prepareJoin(security Security, key []byte) error {
	switch {
	case security == SecurityUnknown:
		return ErrUnsupportedSecurity
	case security&wepEnabled != 0:
		return ErrWEPNotAllowed
	case security&(enterpriseEnabled|fbtEnabled|ibssEnabled|wpsEnabled|wpa3Owe) != 0:
		// No host EAP supplicant, 802.11r, IBSS, WPS or OWE support.
		return ErrUnsupportedSecurity
	}

	if err := validateKey(security, key); err != nil {
		return err
	}

	saeCapable := c.HasCapability("sae")
	if security == SecurityWPA3SAE && !saeCapable {
		return ErrUnsupportedSecurity
	}
	if security == SecurityWPA3WPA2PSK && !saeCapable {
		// Transition mode network: join with WPA2-PSK.
		security = SecurityWPA2AESPSK
	}

	c.beginJoin()

	// Setting wsec overwrites the MFP setting on older firmware, so read it
	// first. Older chips do not support MFP at all.
	mfp := wlMfpNone
	if security != SecurityOpen {
		if v, err := c.getIovarU32(staInterface, IovarStrMfp); err == nil {
			mfp = v
		}
	}

	if err := c.setIoctlU32(staInterface, wlcSetWsec, security.wsec()); err != nil {
		return err
	}

	// Enable roaming in firmware.
	if err := c.setIovarU32(staInterface, IovarStrRoamOff, 0); err != nil && !IsUnsupported(err) {
		return err
	}

	// Supplicant setup; manufacturing firmware lacks these, so failures are
	// ignored.
	supWpa := uint32(0)
	if security&(wpaSecurity|wpa2Security|wpa3Security) != 0 {
		supWpa = 1
	}
	_ = c.setBsscfgIovarU32(staInterface, IovarStrSupWpa, supWpa)
	_ = c.setBsscfgIovarU32(staInterface, IovarStrSupWpa2Eapver, 0xFFFFFFFF)

	if security != SecurityOpen {
		if err := c.setBsscfgIovarU32(staInterface, IovarStrSupWpaTmo, defaultEapolKeyTimeout); err != nil && !IsUnsupported(err) {
			return err
		}

		if security&wpa3Security != 0 {
			if security&wpa2Security != 0 {
				if err := c.setPassphrase(staInterface, key); err != nil {
					return err
				}
			}
			if err := c.setSaePassword(staInterface, key); err != nil {
				return err
			}
		} else {
			if err := c.setPassphrase(staInterface, key); err != nil {
				return err
			}
		}
	}

	// Infrastructure mode.
	if err := c.setIoctlU32(staInterface, wlcSetInfra, 1); err != nil {
		return err
	}

	auth := wlAuthOpenSystem
	if security&wpa3Security != 0 {
		auth = wlAuthSae
	}
	if err := c.setIoctlU32(staInterface, wlcSetAuth, auth); err != nil {
		return err
	}

	switch {
	case security == SecurityWPA3SAE:
		mfp = wlMfpRequired
	case security&(wpa3Security|wpa2Security) != 0:
		mfp = wlMfpCapable
	}
	// Older chipsets might not support MFP; ignore the result.
	_ = c.setIovarU32(staInterface, IovarStrMfp, mfp)

	var wpaAuth uint32
	switch {
	case security == SecurityOpen:
		wpaAuth = wpaAuthDisabled
		// Open networks have no security handshake to complete.
		c.setJoinFlags(staInterface, joinSecurityComplete, 0)
	case security&wpa3Security != 0:
		wpaAuth = wpa3AuthSaePsk
	case security == SecurityWPA2AESPSKSHA256:
		wpaAuth = wpa2AuthPskSha256
	case security&wpa2Security != 0:
		wpaAuth = wpa2AuthPsk
	case security&wpaSecurity != 0:
		wpaAuth = wpaAuthPsk
	}
	if err := c.setIoctlU32(staInterface, wlcSetWpaAuth, wpaAuth); err != nil {
		return err
	}

	return c.enableEvents(staInterface, joinEvents[:]...)
}

func (c *Cyw4343w[HostT, CacheT]) setPassphrase(iface uint32, key []byte) error {
	if len(key) < wsecMinPskLen || len(key) > wsecMaxPskLen {
		return ErrInvalidKey
	}
	var pmk wsecPmkType
	pmk.keyLen = uint16(len(key))
	pmk.flags = wsecPassphrase
	copy(pmk.key[:], key)

	// Give the radio firmware time to be ready to receive the PMK.
	time.Sleep(time.Millisecond)

	b := unsafe.Slice((*byte)(unsafe.Pointer(&pmk)), unsafe.Sizeof(pmk))
	return c.setIoctlBuffer(iface, wlcSetWsecPmk, b)
}

func (c *Cyw4343w[HostT, CacheT]) setSaePassword(iface uint32, key []byte) error {
	if len(key) == 0 || len(key) > wsecMaxSaePasswordLen {
		return ErrInvalidKey
	}
	// wsec_sae_password_t: password_len uint16, password[128]
	var b [2 + wsecMaxSaePasswordLen]byte
	binary.LittleEndian.PutUint16(b[0:], uint16(len(key)))
	copy(b[2:], key)

	time.Sleep(time.Millisecond)
	return c.setIovarBuffer(iface, IovarStrSaePassword, b[:])
}

func (c *Cyw4343w[HostT, CacheT]) beginJoin() {
	c.stateMutex.Lock()
	c.joinStatus[staInterface] = 0
	c.joinAttemptDone = false
	c.staActive = true
	c.stateMutex.Unlock()
}

// endJoin clears the station state after a failed join.
func (c *Cyw4343w[HostT, CacheT]) endJoin(ok bool) {
	if ok {
		return
	}
	c.stateMutex.Lock()
	c.joinStatus[staInterface] = 0
	c.staActive = false
	wasUp := c.linkUp
	c.linkUp = false
	cb := c.linkCallback
	c.stateMutex.Unlock()

	if wasUp && cb != nil {
		cb(false)
	}
}

func (c *Cyw4343w[HostT, CacheT]) waitForJoin(ctx context.Context) error {
	deadline := time.Now().Add(defaultJoinTimeout)
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}

	for {
		c.stateMutex.Lock()
		status := c.joinStatus[staInterface]
		done := c.joinAttemptDone
		c.stateMutex.Unlock()

		err := joinStatusError(status)
		if err == nil {
			return nil
		}

		if done || ctx.Err() != nil || time.Now().After(deadline) {
			if !done && err == ErrNotAuthenticated && status == 0 {
				err = ErrTimeout
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				err = ctxErr
			}
			_ = c.Leave()
			return err
		}

		c.service()
	}
}

// joinStatusError maps the join status flags to a result (port of
// whd_wifi_check_join_status).
func joinStatusError(status uint32) error {
	const al = joinAuthenticated | joinLinkReady
	switch status {
	case joinNoNetworks:
		return ErrNetworkNotFound
	case al | joinEapolM1Timeout:
		return ErrEapolM1Timeout
	case al | joinEapolM3Timeout, al | joinSSIDSet | joinEapolM3Timeout:
		return ErrEapolM3Timeout
	case al | joinEapolG1Timeout, al | joinSSIDSet | joinEapolG1Timeout:
		return ErrEapolG1Timeout
	case al | joinEapolFailure, al | joinSSIDSet | joinEapolFailure:
		return ErrEapolFailure
	case al | joinSSIDSet | joinSecurityComplete:
		return nil
	case 0, joinSecurityComplete:
		return ErrNotAuthenticated
	case al | joinSecurityComplete:
		return ErrJoinInProgress
	case al, al | joinSSIDSet:
		return ErrNotKeyed
	default:
		return ErrJoinFailed
	}
}

func (c *Cyw4343w[HostT, CacheT]) setJoinFlags(bss int, set, clear uint32) {
	c.stateMutex.Lock()
	c.joinStatus[bss] = (c.joinStatus[bss] &^ clear) | set
	c.stateMutex.Unlock()
}

// handleEvent updates internal state from a firmware event before it is
// dispatched to waiters.
func (c *Cyw4343w[HostT, CacheT]) handleEvent(ev *AsyncEvent) {
	switch ev.BssIdx {
	case staInterface:
		c.handleStaEvent(ev)
		if ev.Type == wlcEIf {
			// Creation of the AP bsscfg may be reported on the primary.
			c.handleApEvent(ev)
		}
	case apInterface:
		c.handleApEvent(ev)
	}
}

// handleStaEvent is the port of whd_wifi_join_events_handler. It stays active
// for as long as the station is joining or joined, so link loss and
// re-association are tracked.
func (c *Cyw4343w[HostT, CacheT]) handleStaEvent(ev *AsyncEvent) {
	c.stateMutex.Lock()
	if !c.staActive {
		c.stateMutex.Unlock()
		return
	}

	st := &c.joinStatus[staInterface]
	done := false

	switch ev.Type {
	case wlcEPskSup:
		// Ignore supplicant events while the link is down.
		if *st&joinLinkReady != 0 {
			if ev.Status == wlcSupKeyed {
				*st &^= joinSecurityFlagsMask
				*st |= joinSecurityComplete
			} else {
				done = true
				switch {
				case ev.Status == wlcSupKeyxchangeWaitM1 && ev.Reason == wlcESupWpaPskTmo:
					*st |= joinEapolM1Timeout
				case ev.Status == wlcSupKeyxchangeWaitM3 && ev.Reason == wlcESupWpaPskTmo:
					*st |= joinEapolM3Timeout
				case ev.Status == wlcSupKeyxchangeWaitG1 && ev.Reason == wlcESupWpaPskTmo:
					*st |= joinEapolG1Timeout
				default:
					*st |= joinEapolFailure
				}
			}
		}

	case wlcESetSsid:
		switch ev.Status {
		case wlcEStatusSuccess:
			*st |= joinSSIDSet
		case wlcEStatusNoNetworks:
			*st |= joinNoNetworks
			done = true
		default:
			done = true
		}

	case wlcELink:
		if ev.LinkUp() {
			*st |= joinLinkReady
		} else {
			*st &^= joinLinkReady
		}

	case wlcEDeauthInd, wlcEDisassocInd:
		*st &^= joinAuthenticated | joinLinkReady

	case wlcEAuth:
		switch ev.Status {
		case wlcEStatusSuccess:
			*st |= joinAuthenticated
		case wlcEStatusUnsolicited:
		default:
			done = true
		}
	}

	if done {
		c.joinAttemptDone = true
	}

	up := joinStatusError(*st) == nil
	changed := up != c.linkUp
	c.linkUp = up
	cb := c.linkCallback
	c.stateMutex.Unlock()

	if changed && cb != nil {
		cb(up)
	}
}

// SetLinkCallback registers fn to be called whenever the station link goes up
// (associated and keyed) or down. fn runs on the polling goroutine and must
// not call back into the driver.
func (c *Cyw4343w[HostT, CacheT]) SetLinkCallback(fn func(up bool)) {
	c.stateMutex.Lock()
	c.linkCallback = fn
	c.stateMutex.Unlock()
}

// LinkUp reports whether the station is associated and keyed.
func (c *Cyw4343w[HostT, CacheT]) LinkUp() bool {
	c.stateMutex.Lock()
	up := c.linkUp
	c.stateMutex.Unlock()
	return up
}

// IsReadyToTransceive returns nil when the station interface can pass data,
// or an error describing the join state otherwise.
func (c *Cyw4343w[HostT, CacheT]) IsReadyToTransceive() error {
	c.stateMutex.Lock()
	active := c.staActive
	status := c.joinStatus[staInterface]
	c.stateMutex.Unlock()
	if !active {
		return ErrNotConnected
	}
	return joinStatusError(status)
}

// Leave disassociates the station from its access point.
func (c *Cyw4343w[HostT, CacheT]) Leave() error {
	err := c.setIoctlBuffer(staInterface, wlcDisassoc, nil)

	c.stateMutex.Lock()
	c.joinStatus[staInterface] = 0
	c.staActive = false
	wasUp := c.linkUp
	c.linkUp = false
	cb := c.linkCallback
	c.stateMutex.Unlock()

	if wasUp && cb != nil {
		cb(false)
	}
	return err
}

// Disconnect is an alias for Leave.
func (c *Cyw4343w[HostT, CacheT]) Disconnect() error {
	return c.Leave()
}

// RSSI returns the received signal strength of the associated AP in dBm.
func (c *Cyw4343w[HostT, CacheT]) RSSI() (int32, error) {
	v, err := c.getIoctlU32(staInterface, wlcGetRssi)
	return int32(v), err
}

// BSSID returns the BSSID of the associated access point.
func (c *Cyw4343w[HostT, CacheT]) BSSID() ([6]byte, error) {
	var bssid [6]byte
	if c.IsReadyToTransceive() == ErrNotConnected {
		return bssid, ErrNotConnected
	}
	_, err := c.getIoctlBuffer(staInterface, wlcGetBssid, bssid[:])
	return bssid, err
}

// Channel returns the current hardware channel of the station interface.
func (c *Cyw4343w[HostT, CacheT]) Channel() (uint8, error) {
	return c.channel(staInterface)
}

func (c *Cyw4343w[HostT, CacheT]) channel(iface uint32) (uint8, error) {
	// channel_info_t: hw_channel, target_channel, scan_channel (int32 each).
	var info [12]byte
	if _, err := c.getIoctlBuffer(iface, wlcGetChannel, info[:]); err != nil {
		return 0, err
	}
	return uint8(binary.LittleEndian.Uint32(info[0:])), nil
}

// SetChannel sets the station channel.
func (c *Cyw4343w[HostT, CacheT]) SetChannel(channel uint8) error {
	return c.setIoctlU32(staInterface, wlcSetChannel, uint32(channel))
}

// Channels returns the channels valid in the current country.
func (c *Cyw4343w[HostT, CacheT]) Channels() ([]uint8, error) {
	// wl_uint32_list_t: count followed by the entries.
	maxEntries := min(64, c.maxControlPayload()/4-1)
	resp, err := c.ioctl(staInterface, wlcGetValidChannels, false, binary.LittleEndian.AppendUint32(nil, uint32(maxEntries)), 4*(maxEntries+1))
	if err != nil {
		return nil, err
	}
	defer resp.Close()

	if len(resp.Data) < 4 {
		return nil, errInvalidCommand
	}
	n := int(binary.LittleEndian.Uint32(resp.Data))
	n = min(n, (len(resp.Data)-4)/4)
	channels := make([]uint8, n)
	for i := range channels {
		channels[i] = uint8(binary.LittleEndian.Uint32(resp.Data[4+4*i:]))
	}
	return channels, nil
}

// ConnectedAP returns information about the associated access point.
func (c *Cyw4343w[HostT, CacheT]) ConnectedAP() (ScanResult, error) {
	if err := c.IsReadyToTransceive(); err != nil {
		return ScanResult{}, err
	}
	return c.bssInfo(staInterface)
}

func (c *Cyw4343w[HostT, CacheT]) bssInfo(iface uint32) (ScanResult, error) {
	n := c.maxControlPayload() &^ 3
	req := binary.LittleEndian.AppendUint32(nil, uint32(n))
	resp, err := c.ioctl(iface, wlcGetBssInfo, false, req, n)
	if err != nil {
		return ScanResult{}, err
	}
	defer resp.Close()
	if len(resp.Data) < 4 {
		return ScanResult{}, errInvalidCommand
	}
	r, ok := parseBssInfo(resp.Data[4:], true)
	if !ok {
		return ScanResult{}, errInvalidCommand
	}
	return r, nil
}
