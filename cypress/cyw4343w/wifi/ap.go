package wifi

import (
	"cache"
	"encoding/binary"
	"net/device"
	"time"
)

const (
	apEventTimeout = 10 * time.Second

	bssDown = 0
	bssUp   = 1

	// Multicast rate for a 2.4 GHz AP, in 500 kbit/s units (11 Mbit/s).
	apMulticastRate = 11000000 / 500000

	defaultMaxAssoc = 5
)

// apEvents are the firmware events tracked on the AP interface.
var apEvents = [...]uint32{
	wlcEIf, wlcELink, wlcEAssocInd, wlcEReassocInd, wlcEDisassocInd, wlcEDeauthInd, wlcEDeauth,
}

// APConfig configures a soft access point.
type APConfig struct {
	SSID string
	// Security is SecurityOpen, SecurityWPATKIPPSK, SecurityWPA2AESPSK or
	// SecurityWPA2MixedPSK. The CYW4343W firmware does not support WPA3 AP.
	Security   Security
	Passphrase []byte
	// Channel is the 2.4 GHz channel (1-13). Zero selects channel 1.
	Channel uint8
	// Hidden suppresses the SSID in beacons.
	Hidden bool
	// MAC overrides the AP MAC address. When zero the station MAC with the
	// locally administered bit toggled is used.
	MAC [6]byte
	// BeaconInterval in time units (1.024 ms); zero keeps the default (100).
	BeaconInterval uint16
	// DTIMInterval in beacons; zero keeps the default.
	DTIMInterval uint16
}

// AccessPoint controls the soft AP running on the secondary interface. It
// implements device.NetDevice so it can be registered with the network stack
// alongside the station interface.
type AccessPoint[BusT Bus, CacheT cache.CacheOps] struct {
	c   *Cyw4343w[BusT, CacheT]
	mac [6]byte
}

// AP returns the soft AP interface.
func (c *Cyw4343w[BusT, CacheT]) AP() *AccessPoint[BusT, CacheT] {
	return &c.ap
}

// SendEthernet transmits a raw Ethernet frame on the AP interface.
func (a *AccessPoint[BusT, CacheT]) SendEthernet(frame []byte) error {
	return a.c.sendEthernet(apInterface, frame)
}

// MACAddress returns the AP interface MAC address. It is valid once the AP has
// been started.
func (a *AccessPoint[BusT, CacheT]) MACAddress() ([6]byte, error) {
	if a.mac == ([6]byte{}) {
		mac, err := a.c.MACAddress()
		if err != nil {
			return mac, err
		}
		if a.c.chipId == 43439 {
			return mac, nil
		}
		return apMACFromSTA(mac), nil
	}
	return a.mac, nil
}

// SetRxCallback registers the receive callback for frames arriving on the AP
// interface. The same rules as Cyw4343w.SetRxCallback apply.
func (a *AccessPoint[BusT, CacheT]) SetRxCallback(fn func(frame device.RxFrame)) {
	a.c.ifaces[apInterface].rxCallback = fn
}

// SetClientCallback registers fn to be called when a client associates
// (joined true) or leaves. fn runs on the polling goroutine and must not call
// back into the driver.
func (a *AccessPoint[BusT, CacheT]) SetClientCallback(fn func(mac [6]byte, joined bool)) {
	a.c.stateMutex.Lock()
	a.c.clientCallback = fn
	a.c.stateMutex.Unlock()
}

// IsUp reports whether the AP is running.
func (a *AccessPoint[BusT, CacheT]) IsUp() bool {
	a.c.stateMutex.Lock()
	up := a.c.apUp
	a.c.stateMutex.Unlock()
	return up
}

func apMACFromSTA(mac [6]byte) [6]byte {
	mac[0] ^= 0x02 // Toggle the locally administered bit.
	return mac
}

// bssState queries whether bsscfg bss exists and is up.
func (c *Cyw4343w[BusT, CacheT]) bssState(bss uint32) (uint32, error) {
	p, req, err := c.beginIovar(staInterface, IovarStrBss, false, 4, len(IovarStrBss)+1+4)
	if err != nil {
		return 0, err
	}
	binary.LittleEndian.PutUint32(p, bss)
	resp, err := c.execControl(req)
	if err != nil {
		return 0, err
	}
	if len(resp.Data) < 4 {
		resp.Close()
		return 0, errInvalidCommand
	}
	v := binary.LittleEndian.Uint32(resp.Data)
	resp.Close()
	return v, nil
}

func (c *Cyw4343w[BusT, CacheT]) armApWait() {
	c.stateMutex.Lock()
	c.apWaiting = true
	c.apSignal = false
	c.stateMutex.Unlock()
}

// waitApSignal waits for a WLC_E_LINK or WLC_E_IF event on the AP interface.
func (c *Cyw4343w[BusT, CacheT]) waitApSignal(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		c.stateMutex.Lock()
		signalled := c.apSignal
		if signalled || time.Now().After(deadline) {
			c.apWaiting = false
			c.apSignal = false
			c.stateMutex.Unlock()
			return signalled
		}
		c.stateMutex.Unlock()
		c.service()
	}
}

// Start configures and starts the soft AP (port of whd_wifi_init_ap followed by
// whd_wifi_start_ap for the secondary interface). Start must be called after
// Cyw4343w.Start with APSTA enabled.
func (a *AccessPoint[BusT, CacheT]) Start(cfg APConfig) error {
	c := a.c

	if !c.wlanUp {
		return ErrNotUp
	}
	if !c.apstaEnabled {
		return ErrAPSTADisabled
	}
	if len(cfg.SSID) == 0 || len(cfg.SSID) > ssidLength {
		return ErrInvalidSSID
	}

	switch cfg.Security {
	case SecurityOpen:
	case SecurityWPATKIPPSK, SecurityWPA2AESPSK, SecurityWPA2MixedPSK, SecurityWPA2WPAAESPSK, SecurityWPA2WPAMixedPSK:
		if len(cfg.Passphrase) < wsecMinPskLen || len(cfg.Passphrase) > wsecMaxPskLen {
			return ErrInvalidKey
		}
	default:
		if cfg.Security&wepEnabled != 0 {
			return ErrWEPNotAllowed
		}
		return ErrUnsupportedSecurity
	}

	if a.IsUp() {
		return ErrAPAlreadyUp
	}

	channel := cfg.Channel
	if channel == 0 {
		channel = 1
	}
	if channel > 14 {
		return ErrBadArgument
	}

	// WLC_E_IF for a newly created bsscfg is also watched on the primary
	// interface, since the AP bsscfg may not exist yet.
	if err := c.enableEvent(staInterface, wlcEIf); err != nil {
		return err
	}

	// Does the BSS already exist, and is it up?
	state, err := c.bssState(apInterface)
	if err == nil && state == bssUp {
		c.stateMutex.Lock()
		c.apUp = true
		c.stateMutex.Unlock()
		return nil
	}
	exists := err == nil

	// Limit the AMPDU BlockAck window to 2 frames on the AP, matching WHD /
	// cyw43-driver so 802.11n stations do not overflow the firmware reorder buffer.
	if err := c.setIovarU32(staInterface, IovarStrAmpduBaWindowSize, 2); err != nil && !IsUnsupported(err) {
		return err
	}

	// SSID: bsscfg index, wlc_ssid_t. Setting it creates the bsscfg if needed.
	s, sReq, err := c.beginBsscfgIovar(apInterface, IovarStrSsid, 4+ssidLength)
	if err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(s[0:], uint32(len(cfg.SSID)))
	copy(s[4:], cfg.SSID)
	if !exists {
		c.armApWait()
	}
	if err = c.execControlClose(sReq); err != nil {
		c.stateMutex.Lock()
		c.apWaiting = false
		c.stateMutex.Unlock()
		return err
	}
	if !exists {
		// Wait for the firmware to report the new interface. Continue on
		// timeout: some firmware creates it silently.
		c.waitApSignal(apEventTimeout)
	}

	// Track AP events (link, client association) on the AP bsscfg.
	if err = c.enableEvents(apInterface, apEvents[:]...); err != nil {
		return err
	}

	// Multi-MAC chips need a distinct AP MAC; single-MAC CYW43439 shares the
	// hardware MAC with the station interface unless explicitly overridden.
	mac := cfg.MAC
	if mac == ([6]byte{}) {
		sta, err := c.MACAddress()
		if err != nil {
			return err
		}
		if c.chipId == 43439 {
			mac = sta
		} else {
			mac = apMACFromSTA(sta)
		}
	}
	if cfg.MAC != ([6]byte{}) || c.chipId != 43439 {
		if err = c.setMACAddress(apInterface, mac); err != nil {
			return err
		}
	}
	a.mac = mac

	if c.chipId == 43439 {
		if err = c.setIoctlU32(staInterface, wlcSetChannel, uint32(channel)); err != nil {
			return err
		}
	} else {
		if err = c.setIovarU32(apInterface, IovarStrChanspec, uint32(chanspec20(channel))); err != nil {
			return err
		}
	}

	if err = c.setBsscfgIovarU32(apInterface, IovarStrWsec, cfg.Security.wsec()); err != nil {
		return err
	}

	// The CYW4343W AP does not do MFP; older firmware lacks the IOVAR.
	_ = c.setIovarU32(apInterface, IovarStrMfp, wlMfpNone)

	var wpaAuth uint32
	switch cfg.Security {
	case SecurityOpen:
		wpaAuth = wpaAuthDisabled
	case SecurityWPATKIPPSK:
		wpaAuth = wpaAuthPsk
	default:
		wpaAuth = wpa2AuthPsk | wpaAuthPsk
	}
	if err = c.setBsscfgIovarU32(apInterface, IovarStrWpaAuth, wpaAuth); err != nil {
		return err
	}

	if cfg.Security != SecurityOpen {
		if err = c.setPassphrase(apInterface, cfg.Passphrase); err != nil {
			return err
		}
	}

	if err = c.setIoctlU32(apInterface, wlcSetGmode, gmodeAuto); err != nil && !IsUnsupported(err) {
		return err
	}

	// Raise the multicast rate from the default 1 Mbit/s.
	if err = c.setIovarU32(apInterface, IovarStr2gMulticastRate, apMulticastRate); err != nil {
		return err
	}

	hidden := uint32(0)
	if cfg.Hidden {
		hidden = 1
	}
	if err = c.setIovarU32(apInterface, IovarStrClosednet, hidden); err != nil && !IsUnsupported(err) {
		return err
	}

	if cfg.BeaconInterval != 0 {
		if err = a.SetBeaconInterval(cfg.BeaconInterval); err != nil {
			return err
		}
	}
	dtim := cfg.DTIMInterval
	if dtim == 0 {
		dtim = 1
	}
	if err = a.SetDTIMInterval(dtim); err != nil {
		return err
	}

	// Bring the BSS up and wait for the link event.
	c.armApWait()
	up, upReq, err := c.beginIovar(staInterface, IovarStrBss, true, 8, 0)
	if err != nil {
		c.stateMutex.Lock()
		c.apWaiting = false
		c.stateMutex.Unlock()
		return err
	}
	binary.LittleEndian.PutUint32(up[0:], apInterface)
	binary.LittleEndian.PutUint32(up[4:], bssUp)
	if err = c.execControlClose(upReq); err != nil {
		c.stateMutex.Lock()
		c.apWaiting = false
		c.stateMutex.Unlock()
		return err
	}
	if !c.waitApSignal(apEventTimeout) {
		return ErrTimeout
	}

	c.stateMutex.Lock()
	c.apUp = true
	c.stateMutex.Unlock()
	return nil
}

// Stop brings the soft AP down.
func (a *AccessPoint[BusT, CacheT]) Stop() error {
	c := a.c

	state, err := c.bssState(apInterface)
	if IsNotFound(err) || (err == nil && state != bssUp) {
		c.stateMutex.Lock()
		c.apUp = false
		c.stateMutex.Unlock()
		return nil
	}
	if err != nil {
		return err
	}

	c.armApWait()
	down, downReq, err := c.beginIovar(staInterface, IovarStrBss, true, 8, 0)
	if err != nil {
		c.stateMutex.Lock()
		c.apWaiting = false
		c.stateMutex.Unlock()
		return err
	}
	binary.LittleEndian.PutUint32(down[0:], apInterface)
	binary.LittleEndian.PutUint32(down[4:], bssDown)
	if err = c.execControlClose(downReq); err != nil {
		c.stateMutex.Lock()
		c.apWaiting = false
		c.stateMutex.Unlock()
		return err
	}
	signalled := c.waitApSignal(apEventTimeout)

	c.stateMutex.Lock()
	c.apUp = false
	c.stateMutex.Unlock()

	if !signalled {
		return ErrTimeout
	}
	return nil
}

// MaxAssoc returns the maximum number of clients the AP accepts.
func (a *AccessPoint[BusT, CacheT]) MaxAssoc() (uint32, error) {
	return a.c.getIovarU32(apInterface, IovarStrMaxAssoc)
}

// SetMaxAssoc limits the number of clients the AP accepts.
func (a *AccessPoint[BusT, CacheT]) SetMaxAssoc(n uint32) error {
	return a.c.setIovarU32(apInterface, IovarStrMaxAssoc, n)
}

// Clients returns the MAC addresses of the associated clients.
func (a *AccessPoint[BusT, CacheT]) Clients() ([][6]byte, error) {
	c := a.c
	if !a.IsUp() {
		return nil, nil
	}

	maxClients, err := a.MaxAssoc()
	if err != nil || maxClients == 0 {
		maxClients = defaultMaxAssoc
	}
	maxClients = min(maxClients, uint32((c.maxControlPayload()-4)/6))

	// whd_maclist_t: count, then the addresses.
	n := 4 + 6*int(maxClients)
	p, req, err := c.beginIoctl(apInterface, wlcGetAssoclist, false, 4, n)
	if err != nil {
		return nil, err
	}
	binary.LittleEndian.PutUint32(p, maxClients)
	resp, err := c.execControl(req)
	if err != nil {
		return nil, err
	}

	if len(resp.Data) < 4 {
		resp.Close()
		return nil, errInvalidCommand
	}
	count := int(binary.LittleEndian.Uint32(resp.Data))
	count = min(count, (len(resp.Data)-4)/6)
	clients := make([][6]byte, count)
	for i := range clients {
		for j := 0; j < 6; j++ {
			clients[i][j] = resp.Data[4+6*i+j]
		}
	}
	resp.Close()
	return clients, nil
}

// Deauth disconnects the client mac with the given 802.11 reason code.
func (a *AccessPoint[BusT, CacheT]) Deauth(mac [6]byte, reason uint16) error {
	// scb_val_t: val, ea
	b, req, err := a.c.beginIoctl(apInterface, wlcScbDeauthenticateForReason, true, 12, 0)
	if err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(b[0:], uint32(reason))
	for i := 0; i < 6; i++ {
		b[4+i] = mac[i]
	}
	return a.c.execControlClose(req)
}

// DeauthAll disconnects every associated client.
func (a *AccessPoint[BusT, CacheT]) DeauthAll(reason uint16) error {
	clients, err := a.Clients()
	if err != nil {
		return err
	}
	for _, mac := range clients {
		if err = a.Deauth(mac, reason); err != nil {
			return err
		}
	}
	return nil
}

// ClientRSSI returns the signal strength of an associated client in dBm.
func (a *AccessPoint[BusT, CacheT]) ClientRSSI(mac [6]byte) (int32, error) {
	// client_rssi_t: rssi, mac
	b, req, err := a.c.beginIoctl(apInterface, wlcGetRssi, false, 12, 12)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 6; i++ {
		b[4+i] = mac[i]
	}
	resp, err := a.c.execControl(req)
	if err != nil {
		return 0, err
	}
	if len(resp.Data) < 4 {
		resp.Close()
		return 0, errInvalidCommand
	}
	rssi := int32(binary.LittleEndian.Uint32(resp.Data[0:]))
	resp.Close()
	return rssi, nil
}

// SetBeaconInterval sets the beacon period in time units (1.024 ms).
func (a *AccessPoint[BusT, CacheT]) SetBeaconInterval(interval uint16) error {
	return a.c.setIoctlU32(apInterface, wlcSetBcnprd, uint32(interval))
}

// SetDTIMInterval sets the DTIM period in beacons.
func (a *AccessPoint[BusT, CacheT]) SetDTIMInterval(interval uint16) error {
	return a.c.setIoctlU32(apInterface, wlcSetDtimprd, uint32(interval))
}

// SetChannel moves the running AP to channel using a channel switch
// announcement.
func (a *AccessPoint[BusT, CacheT]) SetChannel(channel uint8) error {
	if channel == 0 || channel > 14 {
		return ErrBadArgument
	}
	// wl_chan_switch_t: mode u8, count u8, chspec u16, reg u8 (+pad)
	b, req, err := a.c.beginIovar(apInterface, IovarStrCsa, true, 6, 0)
	if err != nil {
		return err
	}
	b[0] = 1 // mode: stop transmitting until the switch
	b[1] = 1 // count: switch after one beacon
	binary.LittleEndian.PutUint16(b[2:], chanspec20(channel))
	return a.c.execControlClose(req)
}

// Channel returns the AP's current channel.
func (a *AccessPoint[BusT, CacheT]) Channel() (uint8, error) {
	return a.c.channel(apInterface)
}

// handleApEvent tracks AP interface state (port of whd_handle_apsta_event) and
// client association.
func (c *Cyw4343w[BusT, CacheT]) handleApEvent(ev AsyncEvent) {
	c.stateMutex.Lock()
	switch ev.Type {
	case wlcEIf, wlcELink:
		if c.apWaiting {
			c.apSignal = true
		}
		if ev.Type == wlcELink && !ev.LinkUp() {
			c.apUp = false
		}
		c.stateMutex.Unlock()
		return
	}

	cb := c.clientCallback
	c.stateMutex.Unlock()
	if cb == nil {
		return
	}

	switch ev.Type {
	case wlcEAssocInd, wlcEReassocInd:
		if ev.Status == wlcEStatusSuccess {
			cb(ev.Addr, true)
		}
	case wlcEDisassocInd, wlcEDeauthInd, wlcEDeauth:
		cb(ev.Addr, false)
	}
}
