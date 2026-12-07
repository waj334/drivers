// Package lsm6ds3 implements a portable I2C driver for the STMicroelectronics
// LSM6DS3 and LSM6DS3TR-C 6-axis inertial measurement units (3-axis
// accelerometer, 3-axis gyroscope, and die temperature sensor), used on boards
// such as the Seeed Studio XIAO nRF52840 Sense.
package lsm6ds3

import (
	"encoding/binary"
	"errors"

	"pkg.si-go.dev/chip/core/hal/i2c"
)

// 7-bit I2C addresses per core/hal/i2c convention.
const (
	DefaultAddress uint16 = 0x6A // SA0 = GND (Seeed XIAO nRF52840 Sense)
	AltAddress     uint16 = 0x6B // SA0 = VDD

	WhoAmILSM6DS3    uint8 = 0x69
	WhoAmILSM6DS3TRC uint8 = 0x6A
)

// Register addresses.
const (
	regWhoAmI   uint8 = 0x0F
	regCtrl1XL  uint8 = 0x10
	regCtrl2G   uint8 = 0x11
	regCtrl3C   uint8 = 0x12
	regStatus   uint8 = 0x1E
	regOutTempL uint8 = 0x20 // Followed contiguously by Gyro X/Y/Z (0x22..0x27) and Accel X/Y/Z (0x28..0x2D)
	regOutXLG   uint8 = 0x22
	regOutXLXL  uint8 = 0x28
)

// OutputDataRate configures the accelerometer or gyroscope sampling rate.
type OutputDataRate uint8

const (
	ODRPowerDown OutputDataRate = 0x00
	ODR12_5Hz    OutputDataRate = 0x10
	ODR26Hz      OutputDataRate = 0x20
	ODR52Hz      OutputDataRate = 0x30
	ODR104Hz     OutputDataRate = 0x40
	ODR208Hz     OutputDataRate = 0x50
	ODR416Hz     OutputDataRate = 0x60
	ODR833Hz     OutputDataRate = 0x70
	ODR1660Hz    OutputDataRate = 0x80
)

// AccelRange selects the accelerometer full-scale range.
type AccelRange uint8

const (
	Accel2G  AccelRange = 0x00 // 0.061 mg/LSB
	Accel16G AccelRange = 0x04 // 0.488 mg/LSB (FS_XL = 01b)
	Accel4G  AccelRange = 0x08 // 0.122 mg/LSB (FS_XL = 10b)
	Accel8G  AccelRange = 0x0C // 0.244 mg/LSB (FS_XL = 11b)
)

// GyroRange selects the gyroscope full-scale range.
type GyroRange uint8

const (
	Gyro125DPS  GyroRange = 0x02 // FS_125 = 1 (4.375 mdps/LSB)
	Gyro250DPS  GyroRange = 0x00 // 8.75 mdps/LSB
	Gyro500DPS  GyroRange = 0x04 // 17.50 mdps/LSB
	Gyro1000DPS GyroRange = 0x08 // 35.00 mdps/LSB
	Gyro2000DPS GyroRange = 0x0C // 70.00 mdps/LSB
)

var (
	ErrUnexpectedDeviceID = errors.New("lsm6ds3: unexpected WHO_AM_I register value")
)

// Config configures the LSM6DS3 / LSM6DS3TR-C IMU.
type Config struct {
	Address    uint16 // 7-bit address (0 defaults to DefaultAddress 0x6A)
	AccelODR   OutputDataRate
	AccelRange AccelRange
	GyroODR    OutputDataRate
	GyroRange  GyroRange
}

// DefaultConfig returns a balanced 104 Hz, +/-2g accelerometer, +/-250 dps gyroscope configuration.
func DefaultConfig() Config {
	return Config{
		Address:    DefaultAddress,
		AccelODR:   ODR104Hz,
		AccelRange: Accel2G,
		GyroODR:    ODR104Hz,
		GyroRange:  Gyro250DPS,
	}
}

// Sample holds a synchronized 6-axis inertial and temperature reading.
type Sample struct {
	RawTemp   int16
	RawGyroX  int16
	RawGyroY  int16
	RawGyroZ  int16
	RawAccelX int16
	RawAccelY int16
	RawAccelZ int16

	// Scaled physical units:
	//   - Accel{X,Y,Z}MilliG in milli-g (1000 mg = 1 g = 9.80665 m/s^2)
	//   - Gyro{X,Y,Z}MilliDPS in milli-degrees per second (1000 mdps = 1 deg/s)
	//   - TempMilliC in milli-degrees Celsius (25000 = 25.000 C)
	AccelXMilliG  int32
	AccelYMilliG  int32
	AccelZMilliG  int32
	GyroXMilliDPS int32
	GyroYMilliDPS int32
	GyroZMilliDPS int32
	TempMilliC    int32
}

// Device drives an ST LSM6DS3 or LSM6DS3TR-C over a generic core/hal/i2c bus
// without interface call dispatch.
type Device[BusT i2c.I2C] struct {
	bus         BusT
	addr        uint16
	whoAmI      uint8
	accelUgLSB  int32 // micro-g per LSB
	gyroUdpsLSB int32 // micro-dps per LSB
}

// New constructs an uninitialized LSM6DS3 handle bound to bus. Call Configure to probe and start sampling.
func New[BusT i2c.I2C](bus BusT, addr uint16) *Device[BusT] {
	if addr == 0 {
		addr = DefaultAddress
	}
	return &Device[BusT]{
		bus:         bus,
		addr:        addr,
		accelUgLSB:  61,
		gyroUdpsLSB: 8750,
	}
}

func accelSensitivityUg(r AccelRange) int32 {
	switch r {
	case Accel4G:
		return 122
	case Accel8G:
		return 244
	case Accel16G:
		return 488
	default:
		return 61
	}
}

func gyroSensitivityUdps(r GyroRange) int32 {
	switch r {
	case Gyro125DPS:
		return 4375
	case Gyro500DPS:
		return 17500
	case Gyro1000DPS:
		return 35000
	case Gyro2000DPS:
		return 70000
	default:
		return 8750
	}
}

// Configure verifies WHO_AM_I (0x69 or 0x6A), enables Block Data Update + register
// auto-increment, and programs the accelerometer and gyroscope ODR and full-scale ranges.
func (d *Device[BusT]) Configure(cfg Config) error {
	if cfg.Address != 0 {
		d.addr = cfg.Address
	}

	id, err := d.WhoAmI()
	if err != nil {
		return err
	}
	if id != WhoAmILSM6DS3 && id != WhoAmILSM6DS3TRC {
		return ErrUnexpectedDeviceID
	}
	d.whoAmI = id

	// CTRL3_C: BDU (bit 6 = 0x40) | IF_INC (bit 2 = 0x04).
	if err := d.writeReg(regCtrl3C, 0x44); err != nil {
		return err
	}
	if err := d.writeReg(regCtrl1XL, uint8(cfg.AccelODR)|uint8(cfg.AccelRange)); err != nil {
		return err
	}
	if err := d.writeReg(regCtrl2G, uint8(cfg.GyroODR)|uint8(cfg.GyroRange)); err != nil {
		return err
	}

	d.accelUgLSB = accelSensitivityUg(cfg.AccelRange)
	d.gyroUdpsLSB = gyroSensitivityUdps(cfg.GyroRange)
	return nil
}

// WhoAmI reads register 0x0F (returns 0x69 for LSM6DS3 or 0x6A for LSM6DS3TR-C).
func (d *Device[BusT]) WhoAmI() (uint8, error) {
	var b [1]byte
	if err := d.readRegs(regWhoAmI, b[:]); err != nil {
		return 0, err
	}
	return b[0], nil
}

// IsTRC reports whether the detected silicon is the LSM6DS3TR-C (WHO_AM_I == 0x6A).
func (d *Device[BusT]) IsTRC() bool {
	return d.whoAmI == WhoAmILSM6DS3TRC
}

// ReadSample performs a single 14-byte atomic burst read of temperature, 3-axis
// angular rate, and 3-axis linear acceleration, returning both raw and scaled physical units.
func (d *Device[BusT]) ReadSample() (Sample, error) {
	var buf [14]byte
	if err := d.readRegs(regOutTempL, buf[:]); err != nil {
		return Sample{}, err
	}

	s := Sample{
		RawTemp:   int16(binary.LittleEndian.Uint16(buf[0:2])),
		RawGyroX:  int16(binary.LittleEndian.Uint16(buf[2:4])),
		RawGyroY:  int16(binary.LittleEndian.Uint16(buf[4:6])),
		RawGyroZ:  int16(binary.LittleEndian.Uint16(buf[6:8])),
		RawAccelX: int16(binary.LittleEndian.Uint16(buf[8:10])),
		RawAccelY: int16(binary.LittleEndian.Uint16(buf[10:12])),
		RawAccelZ: int16(binary.LittleEndian.Uint16(buf[12:14])),
	}

	s.AccelXMilliG = (int32(s.RawAccelX) * d.accelUgLSB) / 1000
	s.AccelYMilliG = (int32(s.RawAccelY) * d.accelUgLSB) / 1000
	s.AccelZMilliG = (int32(s.RawAccelZ) * d.accelUgLSB) / 1000

	s.GyroXMilliDPS = (int32(s.RawGyroX) * d.gyroUdpsLSB) / 1000
	s.GyroYMilliDPS = (int32(s.RawGyroY) * d.gyroUdpsLSB) / 1000
	s.GyroZMilliDPS = (int32(s.RawGyroZ) * d.gyroUdpsLSB) / 1000

	if d.whoAmI == WhoAmILSM6DS3TRC {
		// LSM6DS3TR-C temperature sensitivity: 256 LSB/C, 0 LSB = 25 C.
		s.TempMilliC = 25_000 + (int32(s.RawTemp)*1000)/256
	} else {
		// LSM6DS3 temperature sensitivity: 16 LSB/C, 0 LSB = 25 C.
		s.TempMilliC = 25_000 + (int32(s.RawTemp)*1000)/16
	}
	return s, nil
}

func (d *Device[BusT]) writeReg(reg, val uint8) error {
	tx := [2]byte{reg, val}
	return d.bus.Tx(d.addr, tx[:], nil)
}

// readRegs reads consecutive registers from startReg (IF_INC auto-increments
// the address) with a write + repeated START + read transaction.
func (d *Device[BusT]) readRegs(startReg uint8, dst []byte) error {
	tx := [1]byte{startReg}
	return d.bus.Tx(d.addr, tx[:], dst)
}
