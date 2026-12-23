//go:build esp32 || esp32c3 || esp32s2 || esp32s3

package wifi

import (
	"context"
	"event"
	"fmt"
	"net/device"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

const (
	wifiModeNull  int32 = 0
	wifiModeSTA   int32 = 1
	wifiModeAP    int32 = 2
	wifiModeAPSTA int32 = 3

	wifiIfSTA int32 = 0
	wifiIfAP  int32 = 1

	wifiEventReady              int32 = 0
	wifiEventScanDone           int32 = 1
	wifiEventStaStart           int32 = 2
	wifiEventStaStop            int32 = 3
	wifiEventStaConnected       int32 = 4
	wifiEventStaDisconnected    int32 = 5
	wifiEventStaAuthModeChanged int32 = 6
	wifiEventApStart            int32 = 12
	wifiEventApStop             int32 = 13
	wifiEventApStaConnected     int32 = 14
	wifiEventApStaDisconnected  int32 = 15

	espOK              int32 = 0
	espErrNoMem        int32 = 0x101
	espErrInvalidArg   int32 = 0x102
	espErrNotSupported int32 = 0x106
	espErrWifiSSID     int32 = 0x300A
	espErrWifiPass     int32 = 0x300B
	espErrWifiNotConn  int32 = 0x300F

	maxEthernetFrame = 1600
	rxQueueCap       = 64
)

type rxQueuedFrame struct {
	buf    unsafe.Pointer
	eb     unsafe.Pointer
	length uint16
	isAP   bool
}

func mapEspErr(rc int32) error {
	switch rc {
	case espOK:
		return nil
	case espErrNoMem:
		return ErrOutOfMemory
	case espErrInvalidArg:
		return ErrInvalidArg
	case espErrWifiSSID:
		return ErrInvalidSSID
	case espErrWifiPass:
		return ErrInvalidPassword
	case espErrWifiNotConn:
		return ErrNotConnected
	default:
		return fmt.Errorf("esp32/wifi: error %#x (%d)", uint32(rc), rc)
	}
}

var activeDevice atomic.Pointer[Device]

// Device controls the Wi-Fi subsystem and implements device.NetDevice
// for the station interface. Use APDevice() to obtain a device.NetDevice for the
// SoftAP interface.
type Device struct {
	cfg Config

	mu          sync.Mutex
	scanMu      sync.Mutex
	initialized bool
	started     bool
	staEnabled  bool
	apEnabled   bool

	staConnected atomic.Bool
	apStarted    atomic.Bool

	stateMu        sync.Mutex
	connInfo       ConnectedInfo
	lastDisconnect ConnectError
	hasDisconnect  bool
	apClientCb     func(mac [6]byte, aid uint8, joined bool)

	scanDone   atomic.Bool
	scanDoneEv event.Event
	staStateEv event.Event
	txDoneEv   event.Event

	staRxCb atomic.Pointer[func(device.RxFrame)]
	apRxCb  atomic.Pointer[func(device.RxFrame)]

	rxRing    [rxQueueCap]rxQueuedFrame
	rxHead    uint8
	rxTail    uint8
	rxCount   uint8
	rxRunning atomic.Bool
	rxEv      event.Event

	apDev apNetDevice
}

var _ device.NetDevice = (*Device)(nil)

type apNetDevice struct {
	d *Device
}

var _ device.NetDevice = (*apNetDevice)(nil)

// New creates a Wi-Fi controller with the supplied configuration.
// Call Init() to power up the radio, calibrate the PHY, and start the driver.
func New(cfg Config) *Device {
	def := DefaultConfig()
	if cfg.StaticRxBuffers <= 0 {
		cfg.StaticRxBuffers = def.StaticRxBuffers
	}
	if cfg.DynamicRxBuffers <= 0 {
		cfg.DynamicRxBuffers = def.DynamicRxBuffers
	}
	if cfg.DynamicTxBuffers <= 0 {
		cfg.DynamicTxBuffers = def.DynamicTxBuffers
	}
	if cfg.RxBAWindow <= 0 {
		cfg.RxBAWindow = def.RxBAWindow
	}
	if len(cfg.CountryCode) < 2 {
		cfg.CountryCode = def.CountryCode
	}
	d := &Device{cfg: cfg}
	d.apDev.d = d
	return d
}

// NewDefault creates a Wi-Fi controller with DefaultConfig().
func NewDefault() *Device {
	return New(DefaultConfig())
}

// APDevice returns a device.NetDevice backed by the SoftAP interface.
func (d *Device) APDevice() device.NetDevice {
	return &d.apDev
}

// FreeInternalRAM returns the number of free internal-DRAM bytes available to
// the Wi-Fi MAC/DMA allocator.
func FreeInternalRAM() int {
	return radio.FreeInternalRAM()
}

// Init powers on the modem domain, initializes coexistence, WPA
// supplicant, and MAC/PHY layers, and configures regulatory & power-save
// defaults.
func (d *Device) Init() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.initialized {
		return nil
	}
	if !activeDevice.CompareAndSwap(nil, d) {
		return ErrAlreadyInitialized
	}

	radio.AcquireModem()
	radio.SetEventHandler(func(_ unsafe.Pointer, eventID int32, eventData unsafe.Pointer, eventDataSize uintptr) {
		handleWifiEvent(eventID, eventData, eventDataSize)
	})

	dbg := int32(0)
	if d.cfg.Debug {
		dbg = 1
		radio.SetDebug(true)
	}
	if rc := cWifiInitAll(
		int32(d.cfg.StaticRxBuffers),
		int32(d.cfg.DynamicRxBuffers),
		int32(d.cfg.DynamicTxBuffers),
		int32(d.cfg.RxBAWindow),
		dbg,
	); rc != espOK {
		radio.SetEventHandler(nil)
		disableWifiISR()
		radio.ReleaseModem()
		activeDevice.Store(nil)
		return mapEspErr(rc)
	}

	cc := [4]byte{d.cfg.CountryCode[0], d.cfg.CountryCode[1], 0, 0}
	if rc := cWifiSetCountry(&cc, !d.cfg.DisableIEEE80211d); rc != espOK {
		_ = cWifiDeinitAll()
		radio.SetEventHandler(nil)
		disableWifiISR()
		radio.ReleaseModem()
		activeDevice.Store(nil)
		return mapEspErr(rc)
	}

	_ = cWifiSetPS(int32(PowerSaveNone))
	d.initialized = true
	if d.rxRunning.CompareAndSwap(false, true) {
		//sigo:stacksize 12288
		go runWifiRxLoop(d)
	}
	return nil
}

// Close stops Wi-Fi, tears down the WPA supplicant and MAC driver, and powers
// down the modem power domain.
func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.initialized {
		return nil
	}

	d.staConnected.Store(false)
	d.apStarted.Store(false)
	d.rxRunning.Store(false)
	d.rxEv.Signal()
	_ = cWifiDeinitAll()
	radio.SetEventHandler(nil)
	disableWifiISR()
	radio.ReleaseModem()

	d.started = false
	d.staEnabled = false
	d.apEnabled = false
	d.initialized = false
	activeDevice.CompareAndSwap(d, nil)
	return nil
}

// ensureModeLocked ensures Wi-Fi is configured for the requested STA/AP
// interfaces and started (triggering RF/PHY calibration on first start).
// When changing modes while already started, Wi-Fi is stopped first and
// restarted after postConfig (if provided) applies interface settings,
// matching ESP-IDF / esp-radio requirements.
func (d *Device) ensureModeLocked(wantSTA, wantAP bool, postConfig func() int32) error {
	if !d.initialized {
		return ErrNotInitialized
	}

	newSTA := d.staEnabled || wantSTA
	newAP := d.apEnabled || wantAP

	var mode int32
	switch {
	case newSTA && newAP:
		mode = wifiModeAPSTA
	case newSTA:
		mode = wifiModeSTA
	case newAP:
		mode = wifiModeAP
	default:
		mode = wifiModeNull
	}

	modeChanged := newSTA != d.staEnabled || newAP != d.apEnabled
	if modeChanged && d.started {
		_ = cWifiStop()
		d.started = false
	}

	if modeChanged {
		if rc := cWifiSetMode(mode); rc != espOK {
			return mapEspErr(rc)
		}
		d.staEnabled = newSTA
		d.apEnabled = newAP
	}

	if postConfig != nil {
		if rc := postConfig(); rc != espOK {
			return mapEspErr(rc)
		}
	}

	if !d.started && mode != wifiModeNull {
		if rc := cWifiStart(); rc != espOK {
			return mapEspErr(rc)
		}
		d.started = true
		_ = cWifiRegRxcbs(newSTA, newAP)
		if d.cfg.MaxTxPowerQuarterDBm >= 8 && d.cfg.MaxTxPowerQuarterDBm <= 84 {
			_ = cWifiSetMaxTxPower(d.cfg.MaxTxPowerQuarterDBm)
		}
		if newSTA {
			_ = cWifiApplyScanDefaults()
		}
	} else if d.started {
		_ = cWifiRegRxcbs(newSTA, newAP)
	}
	return nil
}

// MACAddress returns the 6-byte IEEE 802.11 station hardware MAC address.
func (d *Device) MACAddress() ([6]byte, error) {
	mac, _ := radio.InterfaceMAC(radio.MACStation)
	return mac, nil
}

// APMACAddress returns the 6-byte SoftAP hardware MAC address.
func (d *Device) APMACAddress() ([6]byte, error) {
	mac, _ := radio.InterfaceMAC(radio.MACSoftAP)
	return mac, nil
}

// SetPowerSave configures 802.11 station modem power saving.
func (d *Device) SetPowerSave(ps PowerSaveMode) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return ErrNotInitialized
	}
	return mapEspErr(cWifiSetPS(int32(ps)))
}

// SetMaxTxPower sets the maximum transmit power in 0.25 dBm units ([8..84],
// corresponding to 2 dBm .. 20 dBm). Must be called after Wi-Fi has started
// (or configured via Config.MaxTxPowerQuarterDBm).
func (d *Device) SetMaxTxPower(quarterDBm int8) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized {
		return ErrNotInitialized
	}
	d.cfg.MaxTxPowerQuarterDBm = quarterDBm
	if !d.started {
		return nil
	}
	return mapEspErr(cWifiSetMaxTxPower(quarterDBm))
}

// RSSI returns the beacon RSSI (in dBm) of the currently associated AP.
func (d *Device) RSSI() (int, error) {
	if !d.staConnected.Load() {
		return 0, ErrNotConnected
	}
	rssi, rc := cWifiStaGetRSSI()
	if rc != espOK {
		return 0, mapEspErr(rc)
	}
	return rssi, nil
}

// IsConnected reports whether the station interface is associated and ready
// to pass Ethernet traffic.
func (d *Device) IsConnected() bool {
	return d.staConnected.Load()
}

// IsAPUp reports whether the SoftAP interface is active.
func (d *Device) IsAPUp() bool {
	return d.apStarted.Load()
}

// Scan performs a 2.4 GHz Wi-Fi scan and returns all discovered access points.
func (d *Device) Scan(ctx context.Context, opts *ScanOptions) ([]ScanResult, error) {
	var results []ScanResult
	err := d.ScanFunc(ctx, opts, func(r ScanResult) {
		results = append(results, r)
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// ScanFunc performs a 2.4 GHz Wi-Fi scan and invokes fn for each discovered
// access point.
func (d *Device) ScanFunc(ctx context.Context, opts *ScanOptions, fn func(ScanResult)) error {
	if !d.scanMu.TryLock() {
		return ErrScanInProgress
	}
	defer d.scanMu.Unlock()

	d.mu.Lock()
	err := d.ensureModeLocked(true, false, nil)
	d.mu.Unlock()
	if err != nil {
		return err
	}

	var o ScanOptions
	if opts != nil {
		o = *opts
	}
	if len(o.SSID) > 32 {
		return ErrInvalidSSID
	}

	var ssidBuf [33]byte
	var ssidPtr *uint8
	if len(o.SSID) > 0 {
		copy(ssidBuf[:], o.SSID)
		ssidPtr = &ssidBuf[0]
	}

	var bssidBuf [6]byte
	var bssidPtr *uint8
	if o.BSSID != nil {
		bssidBuf = *o.BSSID
		bssidPtr = &bssidBuf[0]
	}

	var minMs, maxMs uint32
	if o.Passive {
		if o.PassiveDwell > 0 {
			maxMs = uint32(o.PassiveDwell / time.Millisecond)
		} else {
			maxMs = 120
		}
	} else {
		if o.ActiveMinDwell > 0 {
			minMs = uint32(o.ActiveMinDwell / time.Millisecond)
		}
		if o.ActiveMaxDwell > 0 {
			maxMs = uint32(o.ActiveMaxDwell / time.Millisecond)
		}
	}

	d.scanDone.Store(false)
	d.scanDoneEv.Clear()

	if rc := cWifiScanStart(ssidPtr, bssidPtr, o.Channel, o.ShowHidden, o.Passive, minMs, maxMs); rc != espOK {
		return mapEspErr(rc)
	}

	for !d.scanDone.Load() {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				_ = cWifiScanStop()
				cWifiScanClear()
				return err
			}
		}
		d.scanDoneEv.WaitTimeout(50 * time.Millisecond)
	}

	num, rc := cWifiScanGetNum()
	if rc != espOK {
		cWifiScanClear()
		return mapEspErr(rc)
	}

	for i := uint16(0); i < num; i++ {
		rawSSID, bssid, ch, secCh, rssi, auth, cc, popRC := cWifiScanPopRecord()
		if popRC != espOK {
			break
		}
		slen := 0
		for slen < 32 && rawSSID[slen] != 0 {
			slen++
		}
		if fn != nil {
			fn(ScanResult{
				SSID:             string(rawSSID[:slen]),
				BSSID:            bssid,
				Channel:          ch,
				SecondaryChannel: SecondaryChannel(secCh),
				RSSI:             rssi,
				AuthMode:         AuthMode(auth),
				CountryCode:      cc,
			})
		}
	}

	cWifiScanClear()
	return nil
}

// Connect associates the station interface with the specified access point and
// blocks until the WPA/WPA2/WPA3 handshake completes or ctx is cancelled.
func (d *Device) Connect(ctx context.Context, cfg StationConfig) (ConnectedInfo, error) {
	if len(cfg.SSID) == 0 || len(cfg.SSID) > 32 {
		return ConnectedInfo{}, ErrInvalidSSID
	}
	if len(cfg.Passphrase) > 64 {
		return ConnectedInfo{}, ErrInvalidPassword
	}

	auth := cfg.Auth
	if !cfg.HasExplicitAuth && auth == AuthOpen && len(cfg.Passphrase) > 0 {
		auth = AuthWPAWPA2PSK
	}
	if (auth == AuthWPAPSK || auth == AuthWPA2PSK || auth == AuthWPAWPA2PSK || auth == AuthWPA3PSK || auth == AuthWPA2WPA3PSK) && len(cfg.Passphrase) < 8 {
		return ConnectedInfo{}, ErrInvalidPassword
	}

	retries := cfg.MaxRetries
	if retries == 0 {
		retries = 3
	}

	d.mu.Lock()
	if d.staConnected.Load() {
		_ = cWifiDisconnectNow()
		d.staConnected.Store(false)
	}
	err := d.ensureModeLocked(true, false, func() int32 {
		return cWifiSetStaConfig(
			[]byte(cfg.SSID),
			[]byte(cfg.Passphrase),
			cfg.BSSID,
			cfg.Channel,
			uint32(auth),
			cfg.ListenInterval,
			retries,
		)
	})
	if err != nil {
		d.mu.Unlock()
		return ConnectedInfo{}, err
	}

	d.stateMu.Lock()
	d.hasDisconnect = false
	d.stateMu.Unlock()
	d.staStateEv.Clear()

	if rc := cWifiConnectNow(); rc != espOK {
		d.mu.Unlock()
		return ConnectedInfo{}, mapEspErr(rc)
	}
	d.mu.Unlock()

	for {
		if d.staConnected.Load() {
			d.stateMu.Lock()
			info := d.connInfo
			d.stateMu.Unlock()
			return info, nil
		}

		d.stateMu.Lock()
		failed := d.hasDisconnect
		disc := d.lastDisconnect
		d.stateMu.Unlock()
		if failed {
			return ConnectedInfo{}, &disc
		}

		if ctx != nil {
			if err := ctx.Err(); err != nil {
				_ = cWifiDisconnectNow()
				return ConnectedInfo{}, err
			}
		}
		d.staStateEv.WaitTimeout(50 * time.Millisecond)
	}
}

// Disconnect disassociates the station interface from the current AP.
func (d *Device) Disconnect(ctx context.Context) error {
	d.mu.Lock()
	if !d.initialized {
		d.mu.Unlock()
		return ErrNotInitialized
	}
	if !d.staConnected.Load() {
		d.mu.Unlock()
		return nil
	}
	d.staStateEv.Clear()
	rc := cWifiDisconnectNow()
	d.mu.Unlock()
	if rc != espOK {
		return mapEspErr(rc)
	}

	for d.staConnected.Load() {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		d.staStateEv.WaitTimeout(50 * time.Millisecond)
	}
	return nil
}

// StartAP configures and starts the SoftAP interface (concurrently preserving
// Station mode as AP+STA if Station is already active).
func (d *Device) StartAP(cfg APConfig) error {
	if len(cfg.SSID) == 0 || len(cfg.SSID) > 32 {
		return ErrInvalidSSID
	}
	auth := cfg.Auth
	if len(cfg.Passphrase) > 0 {
		if len(cfg.Passphrase) < 8 || len(cfg.Passphrase) > 63 {
			return ErrInvalidPassword
		}
		if auth == AuthOpen {
			auth = AuthWPA2PSK
		}
	} else {
		auth = AuthOpen
	}
	if auth == AuthWEP {
		return ErrInvalidArg
	}

	ch := cfg.Channel
	if ch == 0 {
		ch = 1
	}
	maxConn := cfg.MaxConnections
	if maxConn == 0 {
		maxConn = 4
	} else if maxConn > 10 {
		maxConn = 10
	}
	beaconInt := cfg.BeaconInterval
	if beaconInt == 0 {
		beaconInt = 100
	}
	dtim := cfg.DTIMPeriod
	if dtim == 0 {
		dtim = 2
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.stateMu.Lock()
	d.apClientCb = cfg.OnStationEvent
	d.stateMu.Unlock()

	if err := d.ensureModeLocked(false, true, func() int32 {
		return cWifiSetApConfig(
			[]byte(cfg.SSID),
			[]byte(cfg.Passphrase),
			ch,
			uint32(auth),
			cfg.Hidden,
			maxConn,
			beaconInt,
			dtim,
		)
	}); err != nil {
		return err
	}

	d.apStarted.Store(true)
	return nil
}

// StopAP disables the SoftAP interface while preserving Station mode if active.
func (d *Device) StopAP() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.initialized || !d.apEnabled {
		return nil
	}

	d.apStarted.Store(false)
	d.apEnabled = false

	if d.started {
		_ = cWifiStop()
		d.started = false
	}

	mode := wifiModeNull
	if d.staEnabled {
		mode = wifiModeSTA
	}
	if rc := cWifiSetMode(mode); rc != espOK {
		return mapEspErr(rc)
	}
	if mode != wifiModeNull {
		if rc := cWifiStart(); rc != espOK {
			return mapEspErr(rc)
		}
		d.started = true
		_ = cWifiApplyScanDefaults()
	}
	return nil
}

// ---------------------------------------------------------------------------
// device.NetDevice Implementation (Station & SoftAP)
// ---------------------------------------------------------------------------

// SetRxCallback registers the Ethernet frame receiver for the station interface.
func (d *Device) SetRxCallback(fn func(frame device.RxFrame)) {
	if fn == nil {
		d.staRxCb.Store(nil)
		return
	}
	cb := fn
	d.staRxCb.Store(&cb)
}

// SendEthernet transmits a raw Ethernet II frame over the station interface.
func (d *Device) SendEthernet(frame []byte) error {
	return d.sendFrame(wifiIfSTA, d.staConnected.Load(), frame)
}

func (a *apNetDevice) MACAddress() ([6]byte, error) {
	return a.d.APMACAddress()
}

func (a *apNetDevice) SetRxCallback(fn func(frame device.RxFrame)) {
	if fn == nil {
		a.d.apRxCb.Store(nil)
		return
	}
	cb := fn
	a.d.apRxCb.Store(&cb)
}

func (a *apNetDevice) SendEthernet(frame []byte) error {
	return a.d.sendFrame(wifiIfAP, a.d.apStarted.Load(), frame)
}

func (d *Device) sendFrame(ifx int32, linkUp bool, frame []byte) error {
	if len(frame) == 0 || len(frame) > maxEthernetFrame {
		return ErrInvalidArg
	}
	if !linkUp {
		return ErrLinkDown
	}

	// Retry briefly if dynamic TX buffers are momentarily full during a burst.
	for attempt := 0; attempt < 8; attempt++ {
		d.txDoneEv.Clear()
		rc := cWifiTx(ifx, unsafe.Pointer(&frame[0]), uint16(len(frame)))
		if rc == espOK {
			return nil
		}
		if rc != espErrNoMem {
			return mapEspErr(rc)
		}
		d.txDoneEv.WaitTimeout(4 * time.Millisecond)
	}
	return ErrOutOfMemory
}

func releaseWifiRxBuf(_, eb unsafe.Pointer, _ uint32) {
	cWifiFreeRxBuf(eb)
}

func (d *Device) enqueueRx(isAP bool, buffer unsafe.Pointer, length uint16, eb unsafe.Pointer) int32 {
	if buffer == nil || length == 0 {
		if eb != nil {
			cWifiFreeRxBuf(eb)
		}
		return espOK
	}
	state := radio.Lock()
	if d.rxCount >= rxQueueCap {
		radio.Unlock(state)
		if eb != nil {
			cWifiFreeRxBuf(eb)
		}
		return espErrNoMem
	}
	d.rxRing[d.rxTail] = rxQueuedFrame{
		buf:    buffer,
		eb:     eb,
		length: length,
		isAP:   isAP,
	}
	d.rxTail = (d.rxTail + 1) % rxQueueCap
	d.rxCount++
	radio.Unlock(state)
	d.rxEv.Signal()
	return espOK
}

//sigo:stacksize 12288
func runWifiRxLoop(d *Device) {
	for {
		d.rxEv.Clear()
		for {
			state := radio.Lock()
			if d.rxCount == 0 {
				radio.Unlock(state)
				break
			}
			item := d.rxRing[d.rxHead]
			d.rxRing[d.rxHead] = rxQueuedFrame{}
			d.rxHead = (d.rxHead + 1) % rxQueueCap
			d.rxCount--
			radio.Unlock(state)

			if !d.rxRunning.Load() {
				cWifiFreeRxBuf(item.eb)
				continue
			}

			var cbPtr *func(device.RxFrame)
			if item.isAP {
				if d.apStarted.Load() {
					cbPtr = d.apRxCb.Load()
				}
			} else {
				if d.staConnected.Load() {
					cbPtr = d.staRxCb.Load()
				}
			}
			if cbPtr == nil || *cbPtr == nil {
				cWifiFreeRxBuf(item.eb)
				continue
			}
			(*cbPtr)(device.RxFrame{
				Data:        unsafe.Slice((*byte)(item.buf), int(item.length)),
				ReleaseFn:   releaseWifiRxBuf,
				ReleaseSlot: item.eb,
			})
		}
		if !d.rxRunning.Load() {
			return
		}
		d.rxEv.Wait()
	}
}

//sigo:export sigoWifiRxSta _sigo_wifi_rx_sta
func sigoWifiRxSta(buffer unsafe.Pointer, length uint16, eb unsafe.Pointer) int32 {
	d := activeDevice.Load()
	if d == nil || !d.rxRunning.Load() {
		if eb != nil {
			cWifiFreeRxBuf(eb)
		}
		return espOK
	}
	return d.enqueueRx(false, buffer, length, eb)
}

//sigo:export sigoWifiRxAp _sigo_wifi_rx_ap
func sigoWifiRxAp(buffer unsafe.Pointer, length uint16, eb unsafe.Pointer) int32 {
	d := activeDevice.Load()
	if d == nil || !d.rxRunning.Load() {
		if eb != nil {
			cWifiFreeRxBuf(eb)
		}
		return espOK
	}
	return d.enqueueRx(true, buffer, length, eb)
}

//sigo:export sigoWifiTxDone _sigo_wifi_tx_done
//sigo:section .iram1
func sigoWifiTxDone(ifidx uint8, data unsafe.Pointer, dataLen unsafe.Pointer, status bool) {
	if d := activeDevice.Load(); d != nil {
		d.txDoneEv.Signal()
	}
}

// ---------------------------------------------------------------------------
// WIFI_EVENT Dispatcher
// ---------------------------------------------------------------------------

func handleWifiEvent(eventID int32, eventData unsafe.Pointer, _ uintptr) {
	d := activeDevice.Load()
	if d == nil {
		return
	}

	switch eventID {
	case wifiEventScanDone:
		d.scanDone.Store(true)
		d.scanDoneEv.Signal()

	case wifiEventStaConnected:
		if eventData != nil {
			ssid, bssid, ch, auth, aid := cUnpackStaConnected(eventData)
			d.stateMu.Lock()
			d.connInfo = ConnectedInfo{
				SSID:     ssid,
				BSSID:    bssid,
				Channel:  ch,
				AuthMode: auth,
				AID:      aid,
			}
			d.hasDisconnect = false
			d.stateMu.Unlock()
		}
		d.staConnected.Store(true)
		_ = cWifiRegRxcbs(true, false)
		d.staStateEv.Signal()

	case wifiEventStaDisconnected:
		var disc ConnectError
		if eventData != nil {
			ssid, bssid, reason, rssi := cUnpackStaDisconnected(eventData)
			disc = ConnectError{
				SSID:   ssid,
				BSSID:  bssid,
				Reason: DisconnectReason(reason),
				RSSI:   rssi,
			}
		}
		d.staConnected.Store(false)
		d.stateMu.Lock()
		d.lastDisconnect = disc
		d.hasDisconnect = true
		d.stateMu.Unlock()
		d.staStateEv.Signal()

	case wifiEventStaStop:
		d.staConnected.Store(false)
		d.staStateEv.Signal()

	case wifiEventApStart:
		d.apStarted.Store(true)
		_ = cWifiRegRxcbs(false, true)

	case wifiEventApStop:
		d.apStarted.Store(false)

	case wifiEventApStaConnected:
		if eventData != nil {
			mac, aid := cUnpackApStaConnected(eventData)
			d.stateMu.Lock()
			cb := d.apClientCb
			d.stateMu.Unlock()
			if cb != nil {
				cb(mac, aid, true)
			}
		}

	case wifiEventApStaDisconnected:
		if eventData != nil {
			mac, aid, _ := cUnpackApStaDisconnected(eventData)
			d.stateMu.Lock()
			cb := d.apClientCb
			d.stateMu.Unlock()
			if cb != nil {
				cb(mac, aid, false)
			}
		}
	}
}

// FactoryMAC returns the factory IEEE 802.11 station MAC address burned into
// eFuse BLOCK1.
func FactoryMAC() [6]byte {
	return radio.FactoryMAC()
}
