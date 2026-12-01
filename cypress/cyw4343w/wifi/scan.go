package wifi

import (
	"context"
	"encoding/binary"
	"time"
)

const (
	escanReqVersion   = 1
	scanActionStart   = 1
	scanActionAbort   = 3
	escanParamsFixed  = 72 // wl_escan_params_t up to channel_list
	escanResultFixed  = 12 // wl_escan_result_t up to bss_info
	bssInfoVersion    = 109
	bssInfoFixed      = 128 // sizeof(wl_bss_info_t)
	bssFlagsBeacon    = 0x01
	bssFlagsOnChannel = 0x04

	defaultScanTimeout = 15 * time.Second

	dot11CapESS     = 0x0001
	dot11CapIBSS    = 0x0002
	dot11CapPrivacy = 0x0010

	ieCountry        = 7
	ieHTCapabilities = 45
	ieRSN            = 48
	ieVendorSpecific = 221
	ieRSNX           = 244

	akm8021X     = 1
	akmPSK       = 2
	akmFT8021X   = 3
	akmFTPSK     = 4
	akmPSKSHA256 = 6
	akmSAESHA256 = 8

	cipherTKIP    = 2
	cipherCCMP128 = 4

	// Chanspec encoding (D11AC format used by the CYW4343x).
	chanspecChanMask = 0x00FF
	chanspecBW20     = 0x1000
	chanspecBand2G   = 0x0000
	chanspecBand5G   = 0xC000
	chanspecBandMask = 0xC000
)

// Scan result flags.
const (
	ScanResultFlagRSSIOffChannel = 0x01
	ScanResultFlagBeacon         = 0x02
	ScanResultFlagSAEH2E         = 0x04
)

// ScanResult describes one access point found by a scan.
type ScanResult struct {
	SSID        string
	BSSID       [6]byte
	RSSI        int16  // dBm.
	MaxDataRate uint32 // kbit/s.
	BSSType     BSSType
	Security    Security
	Channel     uint8
	Band        Band
	CountryCode [2]byte
	Flags       uint8
}

// ScanOptions tunes a scan. The zero value performs an active scan for
// infrastructure networks on all channels with firmware default timings.
type ScanOptions struct {
	Type     ScanType
	BSSType  BSSType
	SSID     string  // Directed scan for this SSID when non-empty.
	BSSID    [6]byte // Restrict to this BSSID when non-zero.
	Channels []uint8 // Restrict to these channels when non-empty.

	// Per-channel timing; zero selects the firmware default.
	ProbesPerChannel int32
	ActiveDwell      time.Duration
	PassiveDwell     time.Duration
	HomeDwell        time.Duration
}

func chanspec20(channel uint8) uint16 {
	band := uint16(chanspecBand2G)
	if channel > 14 {
		band = chanspecBand5G
	}
	return uint16(channel) | chanspecBW20 | band
}

func dwellMs(d time.Duration) uint32 {
	if d <= 0 {
		return 0xFFFFFFFF // -1: firmware default.
	}
	return uint32(d / time.Millisecond)
}

// Scan scans for access points and calls fn for every result. fn runs on the
// calling goroutine. Results may repeat when an AP is seen on more than one
// channel or by both beacon and probe response. Scan returns when the scan
// completes, ctx is done or the scan times out.
func (c *Cyw4343w[HostT, CacheT]) Scan(ctx context.Context, opts *ScanOptions, fn func(ScanResult)) error {
	if !c.scanMutex.TryLock() {
		return ErrScanInProgress
	}
	err := c.scanLocked(ctx, opts, fn)
	c.scanMutex.Unlock()
	return err
}

func (c *Cyw4343w[HostT, CacheT]) scanLocked(ctx context.Context, opts *ScanOptions, fn func(ScanResult)) error {
	var o ScanOptions
	if opts != nil {
		o = *opts
	} else {
		o.BSSType = BSSTypeAny
	}

	if len(o.SSID) > 32 {
		return ErrInvalidSSID
	}
	if len(o.Channels) > 64 {
		return ErrBadArgument
	}

	paramsLen := escanParamsFixed + 2*len(o.Channels)
	if len(IovarStrEscan)+1+paramsLen > c.maxControlPayload() {
		return ErrBadArgument
	}

	waiter, err := c.watchOne(staInterface, wlcEEscanResult)
	if err != nil {
		return err
	}

	// Build wl_escan_params_t directly inside the controlPool slot.
	p, req, err := c.beginIovar(staInterface, IovarStrEscan, true, paramsLen, 0)
	if err != nil {
		c.Unwatch(waiter)
		return err
	}
	binary.LittleEndian.PutUint32(p[0:], escanReqVersion)
	binary.LittleEndian.PutUint16(p[4:], scanActionStart)
	binary.LittleEndian.PutUint16(p[6:], 0) // sync id
	binary.LittleEndian.PutUint32(p[8:], uint32(len(o.SSID)))
	copy(p[12:44], o.SSID)
	if o.BSSID == ([6]byte{}) {
		for i := 44; i < 50; i++ {
			p[i] = 0xFF
		}
	} else {
		for i := 0; i < 6; i++ {
			p[44+i] = o.BSSID[i]
		}
	}
	p[50] = byte(o.BSSType)
	p[51] = byte(o.Type)
	nprobes := uint32(0xFFFFFFFF)
	if o.ProbesPerChannel > 0 {
		nprobes = uint32(o.ProbesPerChannel)
	}
	binary.LittleEndian.PutUint32(p[52:], nprobes)
	binary.LittleEndian.PutUint32(p[56:], dwellMs(o.ActiveDwell))
	binary.LittleEndian.PutUint32(p[60:], dwellMs(o.PassiveDwell))
	binary.LittleEndian.PutUint32(p[64:], dwellMs(o.HomeDwell))
	binary.LittleEndian.PutUint32(p[68:], uint32(len(o.Channels)))
	for i, ch := range o.Channels {
		binary.LittleEndian.PutUint16(p[escanParamsFixed+2*i:], chanspec20(ch))
	}

	if err = c.execControlClose(req); err != nil {
		c.Unwatch(waiter)
		return err
	}

	deadline := time.Now().Add(defaultScanTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	for {
		if err = ctx.Err(); err != nil {
			_ = c.StopScan()
			c.Unwatch(waiter)
			return err
		}

		ev, ok := c.NextEventUntil(waiter, deadline, ctx)
		if !ok {
			if err = ctx.Err(); err != nil {
				_ = c.StopScan()
				c.Unwatch(waiter)
				return err
			}
			_ = c.StopScan()
			c.Unwatch(waiter)
			return ErrTimeout
		}

		switch ev.Status {
		case wlcEStatusPartial:
			result, valid := parseEscanResult(ev.Payload())
			ev.Close()
			if valid && fn != nil {
				fn(result)
			}
		case wlcEStatusSuccess:
			ev.Close()
			c.Unwatch(waiter)
			return nil
		case wlcEStatusNewscan, wlcEStatusNewassoc, wlcEStatusAbort:
			ev.Close()
			c.Unwatch(waiter)
			return ErrScanAborted
		default:
			ev.Close()
		}
	}
}

// NextEventUntil is like NextEvent but also returns early when ctx is done.
func (c *Cyw4343w[HostT, CacheT]) NextEventUntil(w *Waiter[AsyncEvent], deadline time.Time, ctx context.Context) (AsyncEvent, bool) {
	for {
		if ev, ok := c.events.Pop(w); ok {
			return ev, true
		}
		if ctx != nil && ctx.Err() != nil {
			return AsyncEvent{}, false
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			return AsyncEvent{}, false
		}
		c.service()
	}
}

// ScanNetworks performs a scan and returns one result per BSSID, keeping the
// strongest signal seen for each.
func (c *Cyw4343w[HostT, CacheT]) ScanNetworks(ctx context.Context, opts *ScanOptions) ([]ScanResult, error) {
	var results []ScanResult
	err := c.Scan(ctx, opts, func(r ScanResult) {
		for i := range results {
			if results[i].BSSID == r.BSSID {
				if r.RSSI > results[i].RSSI {
					results[i] = r
				}
				return
			}
		}
		results = append(results, r)
	})
	return results, err
}

// ScanWifiNetworks performs a scan and returns the unique, non-hidden SSIDs
// found.
func (c *Cyw4343w[HostT, CacheT]) ScanWifiNetworks() ([]string, error) {
	var networks []string
	err := c.Scan(context.Background(), nil, func(r ScanResult) {
		if r.SSID == "" {
			return
		}
		for _, n := range networks {
			if n == r.SSID {
				return
			}
		}
		networks = append(networks, r.SSID)
	})
	return networks, err
}

// StopScan aborts a scan in progress.
func (c *Cyw4343w[HostT, CacheT]) StopScan() error {
	p, req, err := c.beginIovar(staInterface, IovarStrEscan, true, escanParamsFixed, 0)
	if err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(p[0:], escanReqVersion)
	binary.LittleEndian.PutUint16(p[4:], scanActionAbort)
	return c.execControlClose(req)
}

// parseEscanResult decodes a wl_escan_result_t carrying a single wl_bss_info_t.
func parseEscanResult(payload []byte) (ScanResult, bool) {
	if len(payload) < escanResultFixed+bssInfoFixed {
		return ScanResult{}, false
	}
	if binary.LittleEndian.Uint16(payload[10:]) != 1 {
		return ScanResult{}, false
	}
	return parseBssInfo(payload[escanResultFixed:], false)
}

// parseBssInfo decodes a wl_bss_info_t. When fromBssInfo is true (a
// WLC_GET_BSS_INFO response) a record truncated by the response buffer is
// accepted and off-channel results are not filtered.
func parseBssInfo(bss []byte, fromBssInfo bool) (ScanResult, bool) {
	var r ScanResult

	if len(bss) < bssInfoFixed {
		return r, false
	}
	if binary.LittleEndian.Uint32(bss[0:]) != bssInfoVersion {
		return r, false
	}

	length := binary.LittleEndian.Uint32(bss[4:])
	if length < bssInfoFixed {
		return r, false
	}
	if uint64(length) > uint64(len(bss)) {
		if !fromBssInfo {
			return r, false
		}
		length = uint32(len(bss))
	}
	bss = bss[:length]

	ssidLen := bss[18]
	ieOffset := uint32(binary.LittleEndian.Uint16(bss[116:]))
	ieLength := binary.LittleEndian.Uint32(bss[120:])
	if ssidLen > 32 || ieOffset < bssInfoFixed || ieOffset > length {
		return r, false
	}
	if ieLength > length-ieOffset {
		if !fromBssInfo {
			return r, false
		}
		ieLength = length - ieOffset
	}

	flags := bss[96]
	if !fromBssInfo && flags&bssFlagsOnChannel == 0 {
		// Off-channel (DSSS) results carry unreliable RSSI; WHD ignores them.
		return r, false
	}
	if flags&bssFlagsBeacon != 0 {
		r.Flags |= ScanResultFlagBeacon
	}

	if ssidLen > 0 {
		r.SSID = string(bss[19 : 19+int(ssidLen)])
	}
	for i := 0; i < 6; i++ {
		r.BSSID[i] = bss[8+i]
	}
	r.RSSI = int16(binary.LittleEndian.Uint16(bss[78:]))

	// Maximum legacy rate from the rate set (500 kbit/s units).
	count := binary.LittleEndian.Uint32(bss[52:])
	if count > 16 {
		count = 16
	}
	for i := uint32(0); i < count; i++ {
		rate := uint32(bss[56+i]&0x7F) * 500
		if rate > r.MaxDataRate {
			r.MaxDataRate = rate
		}
	}

	capability := binary.LittleEndian.Uint16(bss[16:])
	switch {
	case capability&dot11CapESS != 0:
		r.BSSType = BSSTypeInfrastructure
	case capability&dot11CapIBSS != 0:
		r.BSSType = BSSTypeAdhoc
	default:
		r.BSSType = BSSTypeUnknown
	}

	ies := bss[ieOffset : ieOffset+ieLength]
	r.Security = securityFromIEs(ies, capability)

	if rsnx := findIE(ies, ieRSNX); len(rsnx) >= 1 && rsnx[0]&(1<<5) != 0 {
		r.Flags |= ScanResultFlagSAEH2E
	}

	if ht := findIE(ies, ieHTCapabilities); len(ht) == 26 {
		info := binary.LittleEndian.Uint16(ht[0:])
		wide := info&(1<<1) != 0
		sgi := info&(1<<5) != 0
		if wide {
			sgi = info&(1<<6) != 0
		}
		mcs := ht[3:19]
		for a := 31; a >= 0; a-- {
			if mcs[a/8]&(1<<(a%8)) != 0 {
				r.MaxDataRate = htRateKbps(a, wide, sgi)
				break
			}
		}
	}

	chanspec := binary.LittleEndian.Uint16(bss[72:])
	nCap := bss[81]
	if nCap != 0 {
		// Use the control (primary 20 MHz) channel for HT and wider BSSs.
		r.Channel = bss[88]
	} else {
		r.Channel = uint8(chanspec & chanspecChanMask)
	}

	switch chanspec & chanspecBandMask {
	case chanspecBand2G:
		r.Band = Band2_4GHz
	case chanspecBand5G:
		r.Band = Band5GHz
	default:
		r.Band = Band6GHz
	}

	if country := findIE(ies, ieCountry); len(country) >= 2 {
		r.CountryCode = [2]byte{country[0], country[1]}
	}

	return r, true
}

// htRateKbps returns the PHY rate of an HT MCS index.
func htRateKbps(mcs int, wide, sgi bool) uint32 {
	// 100 kbit/s units for one spatial stream, MCS 0-7.
	var base = [2][2][8]uint16{
		{ // 20 MHz
			{65, 130, 195, 260, 390, 520, 585, 650},
			{72, 144, 217, 289, 433, 578, 650, 722},
		},
		{ // 40 MHz
			{135, 270, 405, 540, 810, 1080, 1215, 1350},
			{150, 300, 450, 600, 900, 1200, 1350, 1500},
		},
	}
	w, g := 0, 0
	if wide {
		w = 1
	}
	if sgi {
		g = 1
	}
	streams := uint32(mcs/8 + 1)
	return uint32(base[w][g][mcs%8]) * streams * 100
}

// findIE returns the body of the first information element with the given id.
func findIE(ies []byte, id byte) []byte {
	for len(ies) >= 2 {
		l := int(ies[1])
		if 2+l > len(ies) {
			return nil
		}
		if ies[0] == id {
			return ies[2 : 2+l]
		}
		ies = ies[2+l:]
	}
	return nil
}

// findWPAIE returns the body of the WPA (Microsoft OUI type 1) vendor IE.
func findWPAIE(ies []byte) []byte {
	for len(ies) >= 2 {
		l := int(ies[1])
		if 2+l > len(ies) {
			return nil
		}
		body := ies[2 : 2+l]
		if ies[0] == ieVendorSpecific && l >= 4 &&
			body[0] == 0x00 && body[1] == 0x50 && body[2] == 0xF2 && body[3] == 0x01 {
			return body
		}
		ies = ies[2+l:]
	}
	return nil
}

func securityFromIEs(ies []byte, capability uint16) Security {
	var s Security

	if rsn := findIE(ies, ieRSN); len(rsn) >= 8 {
		// version(2) group(4) pairwise_count(2) pairwise(4n) akm_count(2) akm(4m)
		group := rsn[5]
		switch group {
		case cipherTKIP:
			s |= tkipEnabled
		case cipherCCMP128:
			s |= aesEnabled
		}

		pc := int(binary.LittleEndian.Uint16(rsn[6:]))
		off := 8
		if off+4*pc > len(rsn) {
			return s | wpa2Security
		}
		for i := 0; i < pc; i++ {
			switch rsn[off+4*i+3] {
			case cipherTKIP:
				s |= tkipEnabled
			case cipherCCMP128:
				s |= aesEnabled
			}
		}
		off += 4 * pc

		if off+2 <= len(rsn) {
			ac := int(binary.LittleEndian.Uint16(rsn[off:]))
			off += 2
			for i := 0; i < ac && off+4*i+4 <= len(rsn); i++ {
				switch rsn[off+4*i+3] {
				case akmPSK:
					s |= wpa2Security
				case akmPSKSHA256:
					s |= wpa2Security | wpa2Sha256
				case akmSAESHA256:
					s |= wpa3Security
				case akm8021X:
					s |= wpa2Security | enterpriseEnabled
				case akmFT8021X:
					s |= wpa2Security | fbtEnabled | enterpriseEnabled
				case akmFTPSK:
					s |= wpa2Security | fbtEnabled
				}
			}
		}
		return s
	}

	if wpa := findWPAIE(ies); len(wpa) >= 12 {
		// OUI+type(4) version(2) multicast(4) unicast_count(2) unicast(4n) akm_count(2) akm(4m)
		s = wpaSecurity
		switch wpa[9] {
		case cipherTKIP:
			s |= tkipEnabled
		case cipherCCMP128:
			s |= aesEnabled
		}
		uc := int(binary.LittleEndian.Uint16(wpa[10:]))
		off := 12
		for i := 0; i < uc && off+4*i+4 <= len(wpa); i++ {
			if wpa[off+4*i+3] == cipherCCMP128 {
				s |= aesEnabled
			}
		}
		off += 4 * uc
		if off+2 <= len(wpa) {
			ac := int(binary.LittleEndian.Uint16(wpa[off:]))
			off += 2
			for i := 0; i < ac && off+4*i+4 <= len(wpa); i++ {
				if wpa[off+4*i+3] == akm8021X {
					s |= enterpriseEnabled
				}
			}
		}
		return s
	}

	if capability&dot11CapPrivacy != 0 {
		return SecurityWEPPSK
	}
	return SecurityOpen
}
