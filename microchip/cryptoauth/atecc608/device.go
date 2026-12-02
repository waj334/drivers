// Package atecc608 drives the Microchip ATECC608A/B/C CryptoAuthentication
// secure element.
//
// Typical use with the I2C transport:
//
//	t := i2c.New(bus, i2c.Config{})
//	dev, err := atecc608.New(t, cryptoauth.SoftwareCRC(), hash.Software{})
//	if err := dev.Initialize(); err != nil { ... }
//	sig, err := dev.Sign(0, digest)
//
// The CRC-16 and SHA-256 implementations are type parameters. Hardware
// implementations (for example an STM32H7 CRC unit configured with
// cryptoauth.CRCParams) can be passed instead of the software ones at no
// dispatch cost.
//
// The API uses fixed-size arrays for keys, signatures and digests so that
// normal use does not allocate.
package atecc608

import (
	"pkg.si-go.dev/chip/core/hal/crc"
	"pkg.si-go.dev/chip/core/hal/hash"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
)

const (
	SerialNumberSize = 9
	ConfigZoneSize   = 128
	OTPZoneSize      = 64
	PublicKeySize    = 64
	PrivateKeySize   = 32
	SignatureSize    = 64
	DigestSize       = 32
	NumInSize        = 20
	SlotCount        = 16

	// TempKeyID addresses TempKey where a key ID is expected (for example
	// GenKey of an ephemeral private key).
	TempKeyID uint16 = 0xFFFF

	// Config zone offsets.
	offsetChipMode    = 19
	offsetUserExtra   = 84
	offsetLockValue   = 86
	offsetLockConfig  = 87
	offsetSlotLocked  = 88
	offsetChipOptions = 90

	lockUnlocked = 0x55

	// Info modes.
	infoModeRevision = 0x00
	infoModeKeyValid = 0x01
	infoModeState    = 0x02

	// Device family byte of the Info revision (revision[2]).
	familyATECC608 = 0x60
)

// Errors specific to the ATECC608.
const (
	// ErrSecretNotOutput is returned by ECDH when the slot configuration writes
	// the shared secret to the next slot instead of returning it.
	ErrSecretNotOutput cryptoauth.Error = "atecc608: ECDH secret was stored in a slot, not returned"
)

// Device is an ATECC608 secure element reached through transport type T,
// using C for packet CRCs and H for host-side SHA-256 (encrypted reads and
// writes, PrivWrite, IO protection). All three are type parameters so calls
// are direct.
type Device[T cryptoauth.Transport, C crc.CRC, H hash.SHA256] struct {
	dev      *cryptoauth.Device[T, C]
	sha      H
	serial   [SerialNumberSize]byte
	revision [4]byte
}

// New returns a Device using transport t, CRC implementation c (which must
// compute cryptoauth.CRCParams) and SHA-256 implementation h. Call Initialize
// before use.
func New[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](t T, c C, h H) (*Device[T, C, H], error) {
	core, err := cryptoauth.NewDevice(t, c, cryptoauth.ATECC608)
	if err != nil {
		return nil, err
	}
	return &Device[T, C, H]{dev: core, sha: h}, nil
}

// Core returns the underlying protocol device, for commands not wrapped by
// this package.
func (d *Device[T, C, H]) Core() *cryptoauth.Device[T, C] { return d.dev }

// Hash returns the host-side SHA-256 implementation configured for d.
func (d *Device[T, C, H]) Hash() H { return d.sha }

// Initialize wakes the device, verifies that it is an ATECC608, and reads the
// serial number and the clock divider (which selects command execution
// times).
func (d *Device[T, C, H]) Initialize() error {
	rev, err := d.Info(infoModeRevision, 0)
	if err != nil {
		return err
	}
	if rev[2] != familyATECC608 {
		return cryptoauth.ErrWrongDevice
	}
	d.revision = rev

	var block [cryptoauth.BlockSize]byte
	if err = d.ReadZone(cryptoauth.ZoneConfig, 0, 0, 0, block[:]); err != nil {
		return err
	}
	copy(d.serial[0:4], block[0:4])
	copy(d.serial[4:9], block[8:13])
	d.dev.SetClockDivider(block[offsetChipMode])
	return nil
}

// Revision returns the 4-byte revision reported by the Info command.
// Byte 2 is 0x60 for the ATECC608 family; byte 3 identifies the silicon
// revision (for example 0x02 for ATECC608A and 0x03 for ATECC608B).
func (d *Device[T, C, H]) Revision() [4]byte { return d.revision }

// SerialNumber returns the 9-byte serial number.
func (d *Device[T, C, H]) SerialNumber() [SerialNumberSize]byte { return d.serial }

// Info executes the Info command and returns its 4-byte result.
func (d *Device[T, C, H]) Info(mode uint8, param uint16) ([4]byte, error) {
	var out [4]byte
	_, err := d.dev.Execute(cryptoauth.Command{Opcode: cryptoauth.OpInfo, Param1: mode, Param2: param}, out[:])
	return out, err
}

// KeyValid reports whether the ECC private key in slot is valid (meaningful
// for slots with KeyConfig.PersistentDisable).
func (d *Device[T, C, H]) KeyValid(slot uint16) (bool, error) {
	out, err := d.Info(infoModeKeyValid, slot)
	return out[0] != 0, err
}

// State returns the Info "state" word (TempKey and volatile state flags).
func (d *Device[T, C, H]) State() ([4]byte, error) {
	return d.Info(infoModeState, 0)
}

// Sleep puts the device into low-power sleep. Volatile state (TempKey,
// message digest buffer) is lost.
func (d *Device[T, C, H]) Sleep() error { return d.dev.Sleep() }

// Idle puts the device into idle. Volatile state is kept.
func (d *Device[T, C, H]) Idle() error { return d.dev.Idle() }

func (d *Device[T, C, H]) exec(op cryptoauth.Opcode, p1 uint8, p2 uint16, data []byte, resp []byte) (int, error) {
	return d.dev.Execute(cryptoauth.Command{Opcode: op, Param1: p1, Param2: p2, Data: data}, resp)
}

func sexec[T cryptoauth.Transport, C crc.CRC](s cryptoauth.Session[T, C], op cryptoauth.Opcode, p1 uint8, p2 uint16, data []byte, resp []byte) (int, error) {
	return s.Execute(cryptoauth.Command{Opcode: op, Param1: p1, Param2: p2, Data: data}, resp)
}

func checkSlot(slot uint16) error {
	if slot >= SlotCount {
		return cryptoauth.ErrBadParam
	}
	return nil
}
