package winc

import (
	"cache"
	"io"
	"net"
	"pool"
	"sync"
	"sync/atomic"
	"time"

	"pkg.si-go.dev/chip/core/hal/pin"
)

const (
	defaultOutputMode pin.Mode    = 1 // Output across SiGo platform pin HALs
	defaultInputMode  pin.Mode    = 0 // Input across SiGo platform pin HALs
	defaultIRQMode    pin.IRQMode = 2 // FallingEdge across SiGo platform pin HALs
)

// SPI is the host SPI controller contract (matching pkg.si-go.dev/chip/core/hal/spi.SPI).
type SPI interface {
	io.ReadWriter
	Transact(rx, tx []byte) error
	Select()
	Deselect()
}

// Config configures a WINC Device.
type Config[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps] struct {
	SPI    SPIT
	IRQ    PinT
	Enable PinT
	Reset  PinT

	// Optional pin mode overrides. When zero, OutputMode defaults to Output (1),
	// InputMode defaults to Input (0), and IRQMode defaults to FallingEdge (2).
	InputMode  pin.Mode
	OutputMode pin.Mode
	IRQMode    pin.IRQMode

	// DisableIRQ disables host GPIO interrupt registration on IRQ so Poll
	// queries the WINC interrupt status register directly.
	DisableIRQ bool

	// DisableResetPins skips driving Enable and Reset during Initialize/Reset.
	DisableResetPins bool

	// Mode selects Ethernet passthrough (ModeEthernet, the default zero value)
	// or on-chip IP mode (ModeNormal).
	Mode Mode

	// PacketSize sets the SPI burst data packet size (256, 512, 1024, 2048,
	// 4096, or 8192). Zero selects 1024.
	PacketSize uint16

	// RxPool supplies DMA-safe buffers for incoming Ethernet frames in
	// passthrough mode. Required to deliver frames to net.NetDevice.
	RxPool *pool.FixedPool[CacheT]

	// TxPool optionally supplies DMA-safe staging buffers for outgoing
	// Ethernet frames. When nil, SendEthernet transmits directly from an inline
	// header buffer and the caller's frame slice without heap allocation.
	TxPool *pool.FixedPool[CacheT]

	Debug bool
}

// FirmwareInfo describes the running WINC firmware and minimum required driver revision.
type FirmwareInfo struct {
	ChipID        uint32
	FirmwareMajor uint8
	FirmwareMinor uint8
	FirmwarePatch uint8
	DriverMajor   uint8
	DriverMinor   uint8
	DriverPatch   uint8
	SVNRevision   uint16
}

// String formats the firmware version as "major.minor.patch".
func (f FirmwareInfo) String() string {
	var buf [16]byte
	n := dbgPutUint(buf[:], 0, uint32(f.FirmwareMajor))
	buf[n] = '.'
	n++
	n = dbgPutUint(buf[:], n, uint32(f.FirmwareMinor))
	buf[n] = '.'
	n++
	n = dbgPutUint(buf[:], n, uint32(f.FirmwarePatch))
	return string(buf[:n])
}

func (f FirmwareInfo) versionCode() uint16 {
	return (uint16(f.FirmwareMajor) << 8) | (uint16(f.FirmwareMinor&0x0F) << 4) | uint16(f.FirmwarePatch&0x0F)
}

// Device drives an ATWINC1500 controller over SPI and implements net.NetDevice
// in Ethernet passthrough mode.
type Device[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps] struct {
	spi              SPIT
	irq              PinT
	enable           PinT
	reset            PinT
	inputMode        pin.Mode
	outputMode       pin.Mode
	irqMode          pin.IRQMode
	disableIRQ       bool
	disableResetPins bool
	mode             Mode
	packetSize       uint16
	debug            bool

	rxPool *pool.FixedPool[CacheT]
	txPool *pool.FixedPool[CacheT]

	// Per-slot generation counters for idempotent, zero-allocation net.RxFrame release.
	rxSlotGen [128]atomic.Uint32

	// Inline protocol scratch buffers (never escape coroutine stacks).
	spiCmdBuf [9]byte
	spiRspBuf [4]byte
	spiTwoBuf [2]byte
	hifHdrBuf [ethernetHeaderOffset]byte
	ctrlBuf   [160]byte
	rxScratch [64]byte

	initialized  bool
	downloadMode bool
	crcEnabled   bool
	chipID       uint32
	fwInfo       FirmwareInfo
	sleepMode    PowerSaveMode
	chipSleepCnt uint8
	rxDone       uint8
	rxAddr       uint32
	rxSize       uint32

	mac      [6]byte
	macValid bool

	irqPending atomic.Uint32

	rxCallback   func(frame net.RxFrame)
	linkCallback func(up bool)
	pollCb       deferredCallback

	// Station / scan / query state, guarded by stateMutex.
	wifiState         WifiState
	connErr           uint8
	joinDone          bool
	joinActive        bool
	defaultConnStatus int8
	defaultConnDone   bool
	apEnabled         bool

	scanCount      uint8
	scanState      int8
	scanDone       bool
	scanInProgress bool
	scanRes        ScanResult
	scanCbRes      ScanResult
	scanResReady   bool

	rssiVal       int8
	rssiReady     bool
	connInfo      ConnectionInfo
	connInfoReady bool
	sysTime       SystemTime
	sysTimeReady  bool
	ipConfig      IPConfig
	ipConfigured  bool

	pollMutex  sync.Mutex // Serializes Poll loops.
	ctrlMutex  sync.Mutex // Serializes staging into ctrlBuf.
	hifMutex   sync.Mutex // Serializes HIF register/DMA sequences.
	spiMutex   sync.Mutex // Serializes low-level SPI transactions.
	stateMutex sync.Mutex // Guards asynchronous Wi-Fi event state.
	scanMutex  sync.Mutex // Serializes active Scan calls.
}

// New allocates a zeroed WINC Device. Use Configure before Initialize, or
// declare a static Device variable and call Configure directly for zero heap allocation.
func New[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps]() *Device[SPIT, PinT, CacheT] {
	return new(Device[SPIT, PinT, CacheT])
}

// NewWithConfig creates and configures a WINC Device.
func NewWithConfig[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps](
	cfg Config[SPIT, PinT, CacheT],
) (*Device[SPIT, PinT, CacheT], error) {
	d := new(Device[SPIT, PinT, CacheT])
	if err := d.Configure(cfg); err != nil {
		return nil, err
	}
	return d, nil
}

// Configure initializes the driver configuration in place without heap allocation.
func (d *Device[SPIT, PinT, CacheT]) Configure(cfg Config[SPIT, PinT, CacheT]) error {
	pktSz := cfg.PacketSize
	if pktSz == 0 {
		pktSz = defaultPacketSize
	}
	switch pktSz {
	case 256, 512, 1024, 2048, 4096, 8192:
	default:
		return ErrInvalidPacketSize
	}

	outMode := cfg.OutputMode
	if outMode == 0 && cfg.InputMode == 0 {
		outMode = defaultOutputMode
	}
	irqMode := cfg.IRQMode
	if irqMode == 0 {
		irqMode = defaultIRQMode
	}

	d.pollMutex.Lock()
	d.hifMutex.Lock()

	d.spi = cfg.SPI
	d.irq = cfg.IRQ
	d.enable = cfg.Enable
	d.reset = cfg.Reset
	d.inputMode = cfg.InputMode
	d.outputMode = outMode
	d.irqMode = irqMode
	d.disableIRQ = cfg.DisableIRQ
	d.disableResetPins = cfg.DisableResetPins
	d.mode = cfg.Mode
	d.packetSize = pktSz
	d.rxPool = cfg.RxPool
	d.txPool = cfg.TxPool
	d.debug = cfg.Debug

	d.initialized = false
	d.downloadMode = false
	d.macValid = false

	d.hifMutex.Unlock()
	d.pollMutex.Unlock()
	return nil
}

// Initialize resets the WINC SoC (unless DisableResetPins is set), initializes
// the SPI protocol, boots the firmware in the configured Mode (ModeEthernet by
// default), enables chip interrupts, and caches the firmware version and MAC.
func (d *Device[SPIT, PinT, CacheT]) Initialize() error {
	d.pollMutex.Lock()
	if d.initialized {
		d.pollMutex.Unlock()
		return nil
	}

	if !d.disableIRQ {
		d.irq.SetInterrupt(d.irqMode, nil)
		d.irq.SetMode(d.inputMode)
	}

	if !d.disableResetPins {
		d.hardwareResetPulse()
	}

	d.hifMutex.Lock()
	err := d.hifInitLocked()
	d.hifMutex.Unlock()
	if err != nil {
		d.pollMutex.Unlock()
		return err
	}

	d.irqPending.Store(0)
	if !d.disableIRQ {
		d.irq.SetInterrupt(d.irqMode, d.irqHandler)
	}

	d.initialized = true
	d.downloadMode = false
	d.pollMutex.Unlock()
	return nil
}

// Reset disables interrupts, clears driver state, and pulses CHIP_EN and RESETN.
func (d *Device[SPIT, PinT, CacheT]) Reset() {
	d.pollMutex.Lock()
	if !d.disableIRQ {
		d.irq.SetInterrupt(d.irqMode, nil)
	}

	d.hifMutex.Lock()
	d.resetStateLocked()
	d.hifMutex.Unlock()

	if !d.disableResetPins {
		d.hardwareResetPulse()
	}
	d.pollMutex.Unlock()
}

// Deinit halts the running WINC firmware and detaches the host IRQ handler.
func (d *Device[SPIT, PinT, CacheT]) Deinit() error {
	d.pollMutex.Lock()
	if !d.disableIRQ {
		d.irq.SetInterrupt(d.irqMode, nil)
	}

	d.hifMutex.Lock()
	var err error
	if d.initialized {
		_ = d.chipWakeLocked()
		if reg, rerr := d.readRegister(regGlbReset0); rerr == nil {
			err = d.writeRegister(regGlbReset0, reg&^nbit10)
		} else {
			err = rerr
		}
	}
	d.resetStateLocked()
	d.hifMutex.Unlock()
	d.pollMutex.Unlock()
	return err
}

func (d *Device[SPIT, PinT, CacheT]) hardwareResetPulse() {
	d.enable.SetMode(d.outputMode)
	d.reset.SetMode(d.outputMode)
	d.enable.Low()
	d.reset.Low()
	time.Sleep(50 * time.Millisecond)
	d.enable.High()
	time.Sleep(10 * time.Millisecond)
	d.reset.High()
	time.Sleep(10 * time.Millisecond)
}

func (d *Device[SPIT, PinT, CacheT]) resetStateLocked() {
	d.initialized = false
	d.downloadMode = false
	d.chipID = 0
	d.fwInfo = FirmwareInfo{}
	d.sleepMode = PowerSaveDisabled
	d.chipSleepCnt = 0
	d.rxDone = 0
	d.rxAddr = 0
	d.rxSize = 0
	d.macValid = false
	d.irqPending.Store(0)

	d.stateMutex.Lock()
	d.wifiState = WifiStateDisconnected
	d.connErr = 0
	d.joinDone = false
	d.joinActive = false
	d.defaultConnDone = false
	d.apEnabled = false
	d.scanInProgress = false
	d.scanDone = false
	d.scanResReady = false
	d.rssiReady = false
	d.connInfoReady = false
	d.sysTimeReady = false
	d.ipConfigured = false
	d.stateMutex.Unlock()
}

func (d *Device[SPIT, PinT, CacheT]) irqHandler(PinT) {
	d.irqPending.Add(1)
}

// Pending reports whether an unserviced interrupt has been latched.
func (d *Device[SPIT, PinT, CacheT]) Pending() bool {
	if d.irqPending.Load() > 0 {
		return true
	}
	if !d.disableIRQ {
		return !d.irq.Get()
	}
	return false
}

// ChipID returns the cached WINC silicon ID (for example 0x1503A0 for ATWINC1500 rev 3A0).
func (d *Device[SPIT, PinT, CacheT]) ChipID() uint32 {
	return d.chipID
}

// Firmware returns the firmware and driver revision read during Initialize.
func (d *Device[SPIT, PinT, CacheT]) Firmware() FirmwareInfo {
	return d.fwInfo
}
