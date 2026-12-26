package gt911

import (
	"time"

	"pkg.si-go.dev/chip/core/hal/i2c"
	"pkg.si-go.dev/chip/core/hal/pin"
)

const (
	// The GT911 answers at 7-bit address 0x5D or 0x14, selected by the
	// level of INT during reset.
	Address5D uint16 = 0x5D
	Address14 uint16 = 0x14

	busAddress = Address5D

	MaxI2CClockHz  = 400_000
	MaxTouchPoints = 5
)

const (
	regCommand        = 0x8040
	regESDCheck       = 0x8041
	regCommandCheck   = 0x8046
	regConfigStart    = 0x8047
	regConfigVersion  = 0x8047
	regXOutputMax     = 0x8048
	regYOutputMax     = 0x804A
	regTouchNumber    = 0x804C
	regModuleSwitch1  = 0x804D
	regConfigEnd      = 0x80FE
	regConfigChecksum = 0x80FF
	regConfigFresh    = 0x8100

	regProductID        = 0x8140
	regCoordinateStatus = 0x814E
	regTouchDataStart   = 0x814F
)

const (
	commandReadCoordinates = 0x00
	commandReadDiffData    = 0x01
	commandReadRawData     = 0x02
	commandBaselineUpdate  = 0x03
	commandCalibrate       = 0x04
	commandScreenOff       = 0x05
	commandEnterChargeMode = 0x06
	commandExitChargeMode  = 0x07
	commandGestureMode     = 0x08

	commandESDCheck = 0xAA
)

const (
	coordinateStatusReady       = 0x80
	coordinateStatusLargeDetect = 0x40
	coordinateStatusHaveKey     = 0x10
	coordinateStatusTouchMask   = 0x0F

	touchRecordSize  = 8
	configDataLength = regConfigEnd - regConfigStart + 1
	maxWriteLength   = configTotalLength + 2
)

type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrWriteTooLarge   Error = "gt911: write is too large for driver scratch buffer"
	ErrBadTouchCount   Error = "gt911: invalid touch count"
	ErrBufferTooSmall  Error = "gt911: touch buffer is too small"
	ErrBadConfigLength Error = "gt911: bad configuration length"
	ErrClockFrequency  Error = "gt911: unsupported i2c clock frequency"
	ErrIRQMode         Error = "gt911: the controller has no trigger for this IRQ mode"
)

type TouchPoint struct {
	Valid bool
	ID    uint8
	X     uint16
	Y     uint16
	Size  uint16
}

type TouchStatus struct {
	Ready       bool
	LargeDetect bool
	HaveKey     bool
	Count       uint8
}

type Info struct {
	ProductID   [4]byte
	Firmware    uint16
	XResolution uint16
	YResolution uint16
	VendorID    uint8
}

// ProductName returns the product ID as a string. The register holds up to
// four ASCII characters padded with NUL bytes (e.g. "911\x00"); the padding is
// trimmed.
func (i Info) ProductName() string {
	n := 0
	for n < len(i.ProductID) && i.ProductID[n] != 0 {
		n++
	}
	return string(i.ProductID[:n])
}

type InterruptTrigger uint8

const (
	InterruptRisingEdge  InterruptTrigger = 0
	InterruptFallingEdge InterruptTrigger = 1
	InterruptLowLevel    InterruptTrigger = 2
	InterruptHighLevel   InterruptTrigger = 3
)

// interruptTrigger returns the GT911 trigger (Module_Switch1 bits 1:0) that
// raises mode on the MCU pin.
func interruptTrigger(mode pin.IRQMode) (InterruptTrigger, error) {
	switch mode {
	case pin.RisingEdge:
		return InterruptRisingEdge, nil
	case pin.FallingEdge:
		return InterruptFallingEdge, nil
	case pin.LowLevel:
		return InterruptLowLevel, nil
	case pin.HighLevel:
		return InterruptHighLevel, nil
	}
	return 0, ErrIRQMode
}

type TouchHandler func([]TouchPoint)

type GT911[
	TransportT i2c.I2C,
	PinT pin.Pin[PinT],
] struct {
	i2c   TransportT
	irq   PinT
	reset PinT

	address          uint16
	clockFrequencyHz uint32

	xResolution uint16
	yResolution uint16
	maxTouches  uint8

	irqMode pin.IRQMode
	trigger InterruptTrigger

	releaseTimeout time.Duration
	lastReport     time.Time

	onTouch         TouchHandler
	readInInterrupt bool
	irqPending      bool
	lastErr         error

	info       Info
	touchCount int
	touches    [MaxTouchPoints]TouchPoint

	// One shared scratch buffer keeps register writes and status reads
	// allocation-free. reg holds the register address of a read, apart from
	// scratch because reads also use scratch as their destination.
	scratch [maxWriteLength]byte
	reg     [2]byte
}

type Config[
	TransportT i2c.I2C,
	PinT pin.Pin[PinT],
] struct {
	I2C   TransportT
	IRQ   PinT
	Reset PinT

	// Address is the 7-bit I2C address, Address5D (the default when zero) or
	// Address14.
	Address uint16

	// Optional. If non-zero, Init sets the I2C bus to this frequency.
	ClockFrequencyHz uint32

	XResolution uint16
	YResolution uint16
	MaxTouches  uint8

	// IRQMode is the INT condition to interrupt on: pin.RisingEdge (the
	// default when zero), pin.FallingEdge, pin.LowLevel or pin.HighLevel. Init
	// writes the matching trigger into the GT911's configuration (Module_Switch1,
	// 0x804D), so the two always agree.
	IRQMode pin.IRQMode

	// ReleaseTimeout, if non-zero, makes Poll report a release (OnTouch with no
	// points) when touches are down and no report has come for this long. The
	// GT911 reports about every 10 ms while touched, so a missed release report
	// (a lost interrupt, or a read that raced the update) would otherwise leave
	// the touches down. Poll must then keep being called while Touching
	// reports true, not only on interrupts. 100 ms is a reasonable value.
	ReleaseTimeout time.Duration

	// OnTouch is called by HandleInterrupt/Poll after a successful coordinate read.
	// The slice is backed by the driver; copy it if it must outlive the callback.
	OnTouch TouchHandler

	// Leave this false for normal ISR use. When false, the IRQ handler only marks
	// the driver pending and clears the MCU interrupt; call HandleInterrupt outside
	// the ISR to perform the I2C transaction.
	ReadInInterrupt bool
}

func NewGT911[
	TransportT i2c.I2C,
	PinT pin.Pin[PinT],
](config Config[TransportT, PinT]) (*GT911[TransportT, PinT], error) {
	address := config.Address
	if address == 0 {
		address = busAddress
	}

	irqMode := config.IRQMode
	if irqMode == pin.NoEdge {
		irqMode = pin.RisingEdge
	}
	trigger, err := interruptTrigger(irqMode)
	if err != nil {
		return nil, err
	}

	maxTouches := config.MaxTouches
	if maxTouches == 0 {
		maxTouches = MaxTouchPoints
	}
	if maxTouches > MaxTouchPoints {
		maxTouches = MaxTouchPoints
	}

	return &GT911[TransportT, PinT]{
		i2c:   config.I2C,
		irq:   config.IRQ,
		reset: config.Reset,

		address:          address,
		clockFrequencyHz: config.ClockFrequencyHz,

		xResolution: config.XResolution,
		yResolution: config.YResolution,
		maxTouches:  maxTouches,

		irqMode: irqMode,
		trigger: trigger,

		releaseTimeout: config.ReleaseTimeout,

		onTouch:         config.OnTouch,
		readInInterrupt: config.ReadInInterrupt,
	}, nil
}

func (g *GT911[TransportT, PinT]) Init() error {
	if g.clockFrequencyHz != 0 {
		clock := g.clockFrequencyHz
		if clock > MaxI2CClockHz {
			clock = MaxI2CClockHz
		}
		if err := g.i2c.SetFrequency(clock); err != nil {
			return ErrClockFrequency
		}
	}

	g.Reset()

	if err := g.writeCommand(commandReadCoordinates); err != nil {
		return err
	}
	time.Sleep(10 * time.Millisecond)

	info, err := g.ReadInfo()
	if err != nil {
		return err
	}
	g.info = info

	if err := g.SetupConfig(g.maxTouches); err != nil {
		return err
	}

	time.Sleep(50 * time.Millisecond)

	if err := g.ClearTouchStatus(); err != nil {
		return err
	}

	g.irq.SetInterrupt(g.irqMode, g.irqHandler)
	return nil
}

// SetupConfig sets the maximum number of touches and the INT trigger (to
// match the IRQ mode the driver was given) in the GT911's configuration, and
// writes it back with a new checksum.
func (g *GT911[TransportT, PinT]) SetupConfig(maxTouches uint8) error {
	var cfg [configTotalLength]byte

	if err := g.readRegisters(regConfigStart, cfg[:]); err != nil {
		return err
	}

	if cfg[0] == 0 {
		//return ErrBadConfigVersion
	}

	if ConfigChecksum(cfg[:configPayloadLength]) != cfg[configPayloadLength] {
		return ErrBadConfigChecksum
	}

	if maxTouches == 0 {
		maxTouches = MaxTouchPoints
	}
	if maxTouches > MaxTouchPoints {
		maxTouches = MaxTouchPoints
	}

	cfg[configTouchNumberOffset] = maxTouches
	cfg[configModuleSwitch1Offset] = (cfg[configModuleSwitch1Offset] &^ 0x03) | byte(g.trigger)
	cfg[configPayloadLength] = ConfigChecksum(cfg[:configPayloadLength])
	cfg[configPayloadLength+1] = 1 // Config_Fresh

	return g.writeRegisters(regConfigStart, cfg[:])
}

func (g *GT911[TransportT, PinT]) Reset() {
	g.reset.SetMode(pin.Output)

	g.irq.SetInterrupt(g.irqMode, nil)

	// INT selects address during reset.
	g.irq.SetMode(pin.Output)
	g.irq.Set(addressSelectLevel(g.address))

	// Conservative power/reset settle.
	time.Sleep(20 * time.Millisecond)

	// Active-low reset.
	g.reset.Set(false)
	time.Sleep(10 * time.Millisecond)

	g.reset.Set(true)

	// Keep INT driven during the post-reset address-select window.
	time.Sleep(50 * time.Millisecond)

	// Now release INT as input/floating.
	g.irq.SetMode(pin.Input)

	// Let firmware finish booting before I2C/config.
	time.Sleep(50 * time.Millisecond)
}

func (g *GT911[TransportT, PinT]) Info() Info {
	return g.info
}

func (g *GT911[TransportT, PinT]) LastError() error {
	return g.lastErr
}

func (g *GT911[TransportT, PinT]) Pending() bool {
	return g.irqPending
}

// Touches returns the touches of the last report, or none once they have
// been released.
func (g *GT911[TransportT, PinT]) Touches() []TouchPoint {
	return g.touches[:g.touchCount]
}

// Touching reports whether any touch is down, as of the last report. With
// ReleaseTimeout set, keep calling Poll while it is true.
func (g *GT911[TransportT, PinT]) Touching() bool {
	return g.touchCount > 0
}

func (g *GT911[TransportT, PinT]) ReadInfo() (Info, error) {
	var buf [11]byte
	if err := g.readRegisters(regProductID, buf[:]); err != nil {
		return Info{}, err
	}

	return Info{
		ProductID:   [4]byte{buf[0], buf[1], buf[2], buf[3]},
		Firmware:    u16(buf[4], buf[5]),
		XResolution: u16(buf[6], buf[7]),
		YResolution: u16(buf[8], buf[9]),
		VendorID:    buf[10],
	}, nil
}

func (g *GT911[TransportT, PinT]) ReadTouchStatus() (TouchStatus, error) {
	buf := g.scratch[:1]
	if err := g.readRegisters(regCoordinateStatus, buf); err != nil {
		return TouchStatus{}, err
	}
	return decodeStatus(buf[0]), nil
}

func (g *GT911[TransportT, PinT]) ReadTouchPoints(dst []TouchPoint) (TouchStatus, error) {
	status, err := g.ReadTouchStatus()
	if err != nil || !status.Ready {
		return status, err
	}

	count := int(status.Count)
	if count > MaxTouchPoints {
		_ = g.ClearTouchStatus()
		return status, ErrBadTouchCount
	}
	if count > len(dst) {
		return status, ErrBufferTooSmall
	}
	if count == 0 {
		return status, g.ClearTouchStatus()
	}

	dataLen := count * touchRecordSize
	buf := g.scratch[:dataLen]
	if err := g.readRegisters(regTouchDataStart, buf); err != nil {
		return status, err
	}

	for i := range len(dst) {
		if i < count {
			base := i * touchRecordSize
			dst[i] = TouchPoint{
				Valid: true,
				ID:    buf[base+0],
				X:     u16(buf[base+1], buf[base+2]),
				Y:     u16(buf[base+3], buf[base+4]),
				Size:  u16(buf[base+5], buf[base+6]),
			}
		} else {
			dst[i].Valid = false
		}
	}

	if err := g.ClearTouchStatus(); err != nil {
		return status, err
	}
	return status, nil
}

// Poll reads a new report if the GT911 has one and returns the current
// touches: the new report's, or the last report's if there is none. OnTouch
// is called for each new report, and for a release that ReleaseTimeout
// detects.
func (g *GT911[TransportT, PinT]) Poll() (TouchStatus, []TouchPoint, error) {
	status, err := g.ReadTouchPoints(g.touches[:])
	if err != nil {
		g.lastErr = err
		return status, nil, err
	}

	switch {
	case status.Ready:
		g.touchCount = int(status.Count)
		if g.releaseTimeout != 0 {
			g.lastReport = time.Now()
		}
	case g.releaseTimeout != 0 && g.touchCount > 0 && time.Since(g.lastReport) > g.releaseTimeout:
		// The release report never came: report it now.
		g.touchCount = 0
	default:
		return status, g.touches[:g.touchCount], nil
	}

	touches := g.touches[:g.touchCount]
	if g.onTouch != nil {
		g.onTouch(touches)
	}
	return status, touches, nil
}

func (g *GT911[TransportT, PinT]) HandleInterrupt() (TouchStatus, []TouchPoint, error) {
	g.irqPending = false
	return g.Poll()
}

func (g *GT911[TransportT, PinT]) ClearTouchStatus() error {
	return g.writeRegister(regCoordinateStatus, 0)
}

func (g *GT911[TransportT, PinT]) Sleep() error {
	// GT911 expects INT low before the screen-off command.
	g.irq.SetInterrupt(g.irqMode, nil)
	g.irq.SetMode(pin.Output)
	g.irq.Set(false)
	time.Sleep(5 * time.Millisecond)

	if err := g.writeCommand(commandScreenOff); err != nil {
		return err
	}

	// The guide requires >58ms between screen-off and wake.
	time.Sleep(60 * time.Millisecond)
	return nil
}

func (g *GT911[TransportT, PinT]) Wake() {
	// Wake from sleep by driving INT high for 2ms to 5ms.
	g.irq.SetMode(pin.Output)
	g.irq.Set(true)
	time.Sleep(3 * time.Millisecond)
	g.irq.SetMode(pin.Input)
	time.Sleep(50 * time.Millisecond)
	g.irq.SetInterrupt(g.irqMode, g.irqHandler)
}

func (g *GT911[TransportT, PinT]) EnterGestureMode() error {
	return g.writeCommand(commandGestureMode)
}

func (g *GT911[TransportT, PinT]) EnterChargeMode() error {
	return g.writeCommand(commandEnterChargeMode)
}

func (g *GT911[TransportT, PinT]) ExitChargeMode() error {
	return g.writeCommand(commandExitChargeMode)
}

func (g *GT911[TransportT, PinT]) EnableESDCheck() error {
	return g.writeRegister(regESDCheck, commandESDCheck)
}

func (g *GT911[TransportT, PinT]) ReadConfig(dst []byte) error {
	if len(dst) != configDataLength {
		return ErrBadConfigLength
	}
	return g.readRegisters(regConfigStart, dst)
}

func (g *GT911[TransportT, PinT]) WriteConfig(config []byte) error {
	if len(config) != configDataLength {
		return ErrBadConfigLength
	}
	if err := g.writeRegisters(regConfigStart, config); err != nil {
		return err
	}

	fresh := [2]byte{ConfigChecksum(config), 1}
	return g.writeRegisters(regConfigChecksum, fresh[:])
}

func (g *GT911[TransportT, PinT]) SetResolution(x, y uint16, touches uint8) error {
	var config [configDataLength]byte
	if err := g.ReadConfig(config[:]); err != nil {
		return err
	}

	config[regXOutputMax-regConfigStart+0] = byte(x)
	config[regXOutputMax-regConfigStart+1] = byte(x >> 8)
	config[regYOutputMax-regConfigStart+0] = byte(y)
	config[regYOutputMax-regConfigStart+1] = byte(y >> 8)
	if touches != 0 {
		if touches > MaxTouchPoints {
			touches = MaxTouchPoints
		}
		config[regTouchNumber-regConfigStart] = touches
	}

	return g.WriteConfig(config[:])
}

func (g *GT911[TransportT, PinT]) SetInterruptTrigger(trigger InterruptTrigger) error {
	var config [configDataLength]byte
	if err := g.ReadConfig(config[:]); err != nil {
		return err
	}

	idx := regModuleSwitch1 - regConfigStart
	config[idx] = (config[idx] &^ 0x03) | (byte(trigger) & 0x03)
	return g.WriteConfig(config[:])
}

func ConfigChecksum(config []byte) byte {
	var sum uint8
	for _, b := range config {
		sum += b
	}
	return ^sum + 1
}

func (g *GT911[TransportT, PinT]) irqHandler(p PinT) {
	g.irqPending = true

	if !g.readInInterrupt {
		return
	}

	_, _, err := g.HandleInterrupt()
	if err != nil {
		g.lastErr = err
	}
}

func (g *GT911[TransportT, PinT]) writeCommand(command byte) error {
	if command > commandExitChargeMode {
		if err := g.writeRegister(regCommandCheck, command); err != nil {
			return err
		}
	}
	return g.writeRegister(regCommand, command)
}

func (g *GT911[TransportT, PinT]) writeRegister(reg uint16, value byte) error {
	// writeRegisters puts the data at this offset anyway.
	data := g.scratch[2:3]
	data[0] = value
	return g.writeRegisters(reg, data)
}

func (g *GT911[TransportT, PinT]) writeRegisters(reg uint16, data []byte) error {
	if len(data)+2 > len(g.scratch) {
		return ErrWriteTooLarge
	}

	buf := g.scratch[:len(data)+2]
	buf[0] = byte(reg >> 8)
	buf[1] = byte(reg)
	copy(buf[2:], data)

	return g.i2c.Tx(g.address, buf, nil)
}

func (g *GT911[TransportT, PinT]) readRegisters(reg uint16, dst []byte) error {
	g.reg = [2]byte{byte(reg >> 8), byte(reg)}

	return g.i2c.Tx(g.address, g.reg[:], dst)
}

func decodeStatus(value byte) TouchStatus {
	return TouchStatus{
		Ready:       value&coordinateStatusReady != 0,
		LargeDetect: value&coordinateStatusLargeDetect != 0,
		HaveKey:     value&coordinateStatusHaveKey != 0,
		Count:       value & coordinateStatusTouchMask,
	}
}

func addressSelectLevel(address uint16) bool {
	switch address {
	case Address14:
		return true
	default:
		return false
	}
}

func u16(lo, hi byte) uint16 {
	return uint16(lo) | uint16(hi)<<8
}
