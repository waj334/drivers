package lsm6ds3

import (
	"encoding/binary"
	"errors"
	"testing"
)

type fakeLSMBus struct {
	regs   [256]byte
	curReg byte
	freq   uint32
}

func (f *fakeLSMBus) SetFrequency(hz uint32) error { f.freq = hz; return nil }
func (f *fakeLSMBus) Frequency() uint32            { return f.freq }

// Tx emulates the LSM6DS3 register protocol: the first written byte selects
// the register, further written bytes are stored from there, and reads
// continue from the selected register.
func (f *fakeLSMBus) Tx(addr uint16, w, r []byte) error {
	if addr != DefaultAddress {
		return errNACK
	}
	if len(w) >= 1 {
		f.curReg = w[0]
		for i := 1; i < len(w); i++ {
			f.regs[int(f.curReg)+i-1] = w[i]
		}
	}
	for i := range r {
		r[i] = f.regs[int(f.curReg)+i]
	}
	return nil
}

var errNACK = errors.New("nack")

func TestLSM6DS3TRCConfigureAndReadSample(t *testing.T) {
	bus := &fakeLSMBus{}
	bus.regs[regWhoAmI] = WhoAmILSM6DS3TRC // 0x6A as on XIAO nRF52840 Sense

	// Stage +1.0g on Z (~16393 LSB @ 0.061 mg/LSB), +10.0 dps on X (1143 LSB @ 8.75 mdps/LSB), +2.0 C above 25 C (512 LSB @ 256 LSB/C).
	binary.LittleEndian.PutUint16(bus.regs[0x20:0x22], uint16(512))
	binary.LittleEndian.PutUint16(bus.regs[0x22:0x24], uint16(1143))
	binary.LittleEndian.PutUint16(bus.regs[0x2C:0x2E], uint16(16393))

	imu := New(bus, DefaultAddress)
	if err := imu.Configure(DefaultConfig()); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if !imu.IsTRC() {
		t.Fatal("expected IsTRC() == true for WHO_AM_I 0x6A")
	}
	if bus.regs[regCtrl3C] != 0x44 {
		t.Fatalf("CTRL3_C = 0x%02x, want 0x44", bus.regs[regCtrl3C])
	}

	s, err := imu.ReadSample()
	if err != nil {
		t.Fatalf("ReadSample: %v", err)
	}
	if s.AccelZMilliG < 995 || s.AccelZMilliG > 1005 {
		t.Fatalf("AccelZMilliG = %d, want ~1000 mg", s.AccelZMilliG)
	}
	if s.GyroXMilliDPS < 9990 || s.GyroXMilliDPS > 10010 {
		t.Fatalf("GyroXMilliDPS = %d, want ~10000 mdps", s.GyroXMilliDPS)
	}
	if s.TempMilliC != 27_000 {
		t.Fatalf("TempMilliC = %d, want 27000 mC", s.TempMilliC)
	}
}
