// Package config models the 128-byte ATECC608 configuration zone.
//
// Decode turns the raw zone into typed fields and Encode writes the fields
// back over a raw zone. Reserved and read-only bits are taken from the zone
// passed to Encode, so Decode followed by Encode is lossless.
package config

import "encoding/binary"

// Size is the size of the configuration zone.
const Size = 128

// Byte offsets in the configuration zone.
const (
	OffsetSerial0     = 0
	OffsetRevision    = 4
	OffsetSerial4     = 8
	OffsetAESEnable   = 13
	OffsetI2CEnable   = 14
	OffsetI2CAddress  = 16
	OffsetCountMatch  = 18
	OffsetChipMode    = 19
	OffsetSlotConfig  = 20
	OffsetCounter0    = 52
	OffsetCounter1    = 60
	OffsetUseLock     = 68
	OffsetVolatileKey = 69
	OffsetSecureBoot  = 70
	OffsetKdfIvLoc    = 72
	OffsetKdfIvStr    = 73
	OffsetUserExtra   = 84
	OffsetUserExtraAd = 85
	OffsetLockValue   = 86
	OffsetLockConfig  = 87
	OffsetSlotLocked  = 88
	OffsetChipOptions = 90
	OffsetX509Format  = 92
	OffsetKeyConfig   = 96

	// FirstWritable is the first byte the Write command can change.
	FirstWritable = 16

	// Unlocked is the LockValue/LockConfig value of an unlocked zone.
	Unlocked = 0x55
)

// SlotConfig holds the access policy of a data slot.
type SlotConfig struct {
	ReadKey     uint8 // Bits 0-3: read key slot or ECC usage bits.
	NoMac       bool  // Bit 4
	LimitedUse  bool  // Bit 5
	EncryptRead bool  // Bit 6
	IsSecret    bool  // Bit 7
	WriteKey    uint8 // Bits 8-11
	WriteConfig uint8 // Bits 12-15
}

// Encode returns the 16-bit little-endian SlotConfig value.
func (s SlotConfig) Encode() uint16 {
	v := uint16(s.ReadKey & 0x0F)
	v |= flag(s.NoMac, 4) | flag(s.LimitedUse, 5) | flag(s.EncryptRead, 6) | flag(s.IsSecret, 7)
	v |= uint16(s.WriteKey&0x0F) << 8
	v |= uint16(s.WriteConfig&0x0F) << 12
	return v
}

// DecodeSlotConfig decodes a 16-bit SlotConfig value.
func DecodeSlotConfig(v uint16) SlotConfig {
	return SlotConfig{
		ReadKey:     uint8(v & 0x0F),
		NoMac:       v&(1<<4) != 0,
		LimitedUse:  v&(1<<5) != 0,
		EncryptRead: v&(1<<6) != 0,
		IsSecret:    v&(1<<7) != 0,
		WriteKey:    uint8(v>>8) & 0x0F,
		WriteConfig: uint8(v>>12) & 0x0F,
	}
}

// KeyType is the KeyConfig.KeyType field.
type KeyType uint8

const (
	KeyTypeP256 KeyType = 4 // NIST P-256 ECC key.
	KeyTypeAES  KeyType = 6 // AES key.
	KeyTypeSHA  KeyType = 7 // SHA key or other data.
)

// KeyConfig describes the key stored in a slot.
type KeyConfig struct {
	Private           bool    // Bit 0
	PubInfo           bool    // Bit 1
	KeyType           KeyType // Bits 2-4
	Lockable          bool    // Bit 5
	ReqRandom         bool    // Bit 6
	ReqAuth           bool    // Bit 7
	AuthKey           uint8   // Bits 8-11
	PersistentDisable bool    // Bit 12
	X509ID            uint8   // Bits 14-15
}

// Encode returns the 16-bit little-endian KeyConfig value (bit 13 is
// reserved and zero).
func (k KeyConfig) Encode() uint16 {
	v := flag(k.Private, 0) | flag(k.PubInfo, 1)
	v |= uint16(k.KeyType&0x07) << 2
	v |= flag(k.Lockable, 5) | flag(k.ReqRandom, 6) | flag(k.ReqAuth, 7)
	v |= uint16(k.AuthKey&0x0F) << 8
	v |= flag(k.PersistentDisable, 12)
	v |= uint16(k.X509ID&0x03) << 14
	return v
}

// DecodeKeyConfig decodes a 16-bit KeyConfig value.
func DecodeKeyConfig(v uint16) KeyConfig {
	return KeyConfig{
		Private:           v&(1<<0) != 0,
		PubInfo:           v&(1<<1) != 0,
		KeyType:           KeyType(v>>2) & 0x07,
		Lockable:          v&(1<<5) != 0,
		ReqRandom:         v&(1<<6) != 0,
		ReqAuth:           v&(1<<7) != 0,
		AuthKey:           uint8(v>>8) & 0x0F,
		PersistentDisable: v&(1<<12) != 0,
		X509ID:            uint8(v>>14) & 0x03,
	}
}

// Clock divider values of ChipMode (stored in bits 3-7).
const (
	ClockDividerM0 uint8 = 0x00
	ClockDividerM1 uint8 = 0x05 // ChipMode bits 7..3 = 0b00101 (0x28).
	ClockDividerM2 uint8 = 0x0D // ChipMode bits 7..3 = 0b01101 (0x68).
)

// ChipMode is byte 19.
type ChipMode struct {
	UserExtraAddIsI2CAddress bool  // Bit 0: UserExtraAdd replaces the I2C address.
	TTLEnable                bool  // Bit 1: input levels follow VCC.
	WatchdogLong             bool  // Bit 2: 10 s watchdog instead of 1.3 s.
	ClockDivider             uint8 // Bits 3-7.
}

func (m ChipMode) encode() byte {
	return byte(flag(m.UserExtraAddIsI2CAddress, 0)|flag(m.TTLEnable, 1)|flag(m.WatchdogLong, 2)) | (m.ClockDivider&0x1F)<<3
}

func decodeChipMode(b byte) ChipMode {
	return ChipMode{
		UserExtraAddIsI2CAddress: b&0x01 != 0,
		TTLEnable:                b&0x02 != 0,
		WatchdogLong:             b&0x04 != 0,
		ClockDivider:             b >> 3,
	}
}

// Output protection levels of ChipOptions.ECDHProtection/KDFProtection.
const (
	OutputClear     uint8 = 0
	OutputEncrypted uint8 = 1
	OutputForbidden uint8 = 2
)

// ChipOptions is bytes 90-91.
type ChipOptions struct {
	PowerOnSelfTest       bool  // Bit 0
	IOProtectionKeyEnable bool  // Bit 1
	KDFAESEnable          bool  // Bit 2
	ECDHProtection        uint8 // Bits 8-9
	KDFProtection         uint8 // Bits 10-11
	IOProtectionKey       uint8 // Bits 12-15: slot of the IO protection key.
}

func (o ChipOptions) encode(old uint16) uint16 {
	v := old &^ 0xFF07 // Keep reserved bits 3-7.
	v |= flag(o.PowerOnSelfTest, 0) | flag(o.IOProtectionKeyEnable, 1) | flag(o.KDFAESEnable, 2)
	v |= uint16(o.ECDHProtection&0x03) << 8
	v |= uint16(o.KDFProtection&0x03) << 10
	v |= uint16(o.IOProtectionKey&0x0F) << 12
	return v
}

func decodeChipOptions(v uint16) ChipOptions {
	return ChipOptions{
		PowerOnSelfTest:       v&(1<<0) != 0,
		IOProtectionKeyEnable: v&(1<<1) != 0,
		KDFAESEnable:          v&(1<<2) != 0,
		ECDHProtection:        uint8(v>>8) & 0x03,
		KDFProtection:         uint8(v>>10) & 0x03,
		IOProtectionKey:       uint8(v>>12) & 0x0F,
	}
}

// Secure boot modes.
const (
	SecureBootDisabled uint8 = 0
	SecureBootFullBoth uint8 = 1
	SecureBootFullSig  uint8 = 2
	SecureBootFullDig  uint8 = 3
)

// SecureBoot is bytes 70-71.
type SecureBoot struct {
	Mode       uint8 // Bits 0-1
	Persistent bool  // Bit 3
	RandNonce  bool  // Bit 4
	SigDigSlot uint8 // Bits 8-11
	PubKeySlot uint8 // Bits 12-15
}

func (b SecureBoot) encode(old uint16) uint16 {
	v := old &^ 0xFF1B // Keep reserved bits 2 and 5-7.
	v |= uint16(b.Mode & 0x03)
	v |= flag(b.Persistent, 3) | flag(b.RandNonce, 4)
	v |= uint16(b.SigDigSlot&0x0F) << 8
	v |= uint16(b.PubKeySlot&0x0F) << 12
	return v
}

func decodeSecureBoot(v uint16) SecureBoot {
	return SecureBoot{
		Mode:       uint8(v & 0x03),
		Persistent: v&(1<<3) != 0,
		RandNonce:  v&(1<<4) != 0,
		SigDigSlot: uint8(v>>8) & 0x0F,
		PubKeySlot: uint8(v>>12) & 0x0F,
	}
}

// Config is the decoded configuration zone.
type Config struct {
	// Read-only fields (bytes 0-15 and the lock bytes); Encode ignores them.
	SerialNumber [9]byte
	Revision     [4]byte
	AESEnable    bool // Byte 13 bit 0.
	I2CEnable    bool // Byte 14 bit 0.
	LockValue    uint8
	LockConfig   uint8

	I2CAddress uint8 // Config-zone byte: 7-bit I2C address << 1 (0xC0 for 0x60).

	CountMatchEnable bool  // Byte 18 bit 0.
	CountMatchKey    uint8 // Byte 18 bits 4-7.

	ChipMode ChipMode

	SlotConfigs [16]SlotConfig

	Counter0 [8]byte
	Counter1 [8]byte

	UseLockEnable bool  // Byte 68 bits 0-3 == 0xA.
	UseLockKey    uint8 // Byte 68 bits 4-7.

	VolatileKeySlot   uint8 // Byte 69 bits 0-3.
	VolatileKeyEnable bool  // Byte 69 bit 7.

	SecureBoot SecureBoot

	KdfIvLoc uint8
	KdfIvStr [2]byte

	UserExtra    uint8
	UserExtraAdd uint8

	SlotLocked uint16 // Bit n clear: slot n is locked.

	ChipOptions ChipOptions

	X509Format [4]byte

	KeyConfigs [16]KeyConfig
}

// ConfigLocked reports whether the configuration zone was locked when the
// zone was read.
func (c *Config) ConfigLocked() bool { return c.LockConfig != Unlocked }

// DataLocked reports whether the data and OTP zones were locked when the
// zone was read.
func (c *Config) DataLocked() bool { return c.LockValue != Unlocked }

// Decode decodes a raw configuration zone.
func Decode(raw [Size]byte) Config {
	var c Config
	copy(c.SerialNumber[0:4], raw[OffsetSerial0:])
	copy(c.SerialNumber[4:9], raw[OffsetSerial4:])
	copy(c.Revision[:], raw[OffsetRevision:])
	c.AESEnable = raw[OffsetAESEnable]&0x01 != 0
	c.I2CEnable = raw[OffsetI2CEnable]&0x01 != 0
	c.LockValue = raw[OffsetLockValue]
	c.LockConfig = raw[OffsetLockConfig]

	c.I2CAddress = raw[OffsetI2CAddress]
	c.CountMatchEnable = raw[OffsetCountMatch]&0x01 != 0
	c.CountMatchKey = raw[OffsetCountMatch] >> 4
	c.ChipMode = decodeChipMode(raw[OffsetChipMode])

	for i := range c.SlotConfigs {
		c.SlotConfigs[i] = DecodeSlotConfig(binary.LittleEndian.Uint16(raw[OffsetSlotConfig+2*i:]))
		c.KeyConfigs[i] = DecodeKeyConfig(binary.LittleEndian.Uint16(raw[OffsetKeyConfig+2*i:]))
	}

	copy(c.Counter0[:], raw[OffsetCounter0:])
	copy(c.Counter1[:], raw[OffsetCounter1:])

	c.UseLockEnable = raw[OffsetUseLock]&0x0F == 0x0A
	c.UseLockKey = raw[OffsetUseLock] >> 4
	c.VolatileKeySlot = raw[OffsetVolatileKey] & 0x0F
	c.VolatileKeyEnable = raw[OffsetVolatileKey]&0x80 != 0

	c.SecureBoot = decodeSecureBoot(binary.LittleEndian.Uint16(raw[OffsetSecureBoot:]))
	c.KdfIvLoc = raw[OffsetKdfIvLoc]
	copy(c.KdfIvStr[:], raw[OffsetKdfIvStr:])

	c.UserExtra = raw[OffsetUserExtra]
	c.UserExtraAdd = raw[OffsetUserExtraAd]
	c.SlotLocked = binary.LittleEndian.Uint16(raw[OffsetSlotLocked:])
	c.ChipOptions = decodeChipOptions(binary.LittleEndian.Uint16(raw[OffsetChipOptions:]))
	copy(c.X509Format[:], raw[OffsetX509Format:])
	return c
}

// Encode writes the writable fields of c over base (typically the zone as
// read from the device) and returns the result. Read-only bytes, lock bytes
// and reserved bits come from base.
func (c *Config) Encode(base [Size]byte) [Size]byte {
	raw := base

	raw[OffsetI2CAddress] = c.I2CAddress
	raw[OffsetCountMatch] = raw[OffsetCountMatch]&0x0E | c.CountMatchKey<<4 | byte(flag(c.CountMatchEnable, 0))
	raw[OffsetChipMode] = c.ChipMode.encode()

	for i := range c.SlotConfigs {
		binary.LittleEndian.PutUint16(raw[OffsetSlotConfig+2*i:], c.SlotConfigs[i].Encode())
		old := binary.LittleEndian.Uint16(raw[OffsetKeyConfig+2*i:])
		binary.LittleEndian.PutUint16(raw[OffsetKeyConfig+2*i:], c.KeyConfigs[i].Encode()|old&(1<<13))
	}

	copy(raw[OffsetCounter0:], c.Counter0[:])
	copy(raw[OffsetCounter1:], c.Counter1[:])

	useLock := c.UseLockKey << 4
	if c.UseLockEnable {
		useLock |= 0x0A
	}
	raw[OffsetUseLock] = useLock
	raw[OffsetVolatileKey] = raw[OffsetVolatileKey]&0x70 | c.VolatileKeySlot&0x0F | byte(flag(c.VolatileKeyEnable, 7))

	binary.LittleEndian.PutUint16(raw[OffsetSecureBoot:], c.SecureBoot.encode(binary.LittleEndian.Uint16(raw[OffsetSecureBoot:])))
	raw[OffsetKdfIvLoc] = c.KdfIvLoc
	copy(raw[OffsetKdfIvStr:], c.KdfIvStr[:])

	raw[OffsetUserExtra] = c.UserExtra
	raw[OffsetUserExtraAd] = c.UserExtraAdd
	binary.LittleEndian.PutUint16(raw[OffsetSlotLocked:], c.SlotLocked)
	binary.LittleEndian.PutUint16(raw[OffsetChipOptions:], c.ChipOptions.encode(binary.LittleEndian.Uint16(raw[OffsetChipOptions:])))
	copy(raw[OffsetX509Format:], c.X509Format[:])
	return raw
}

func flag(b bool, bit uint) uint16 {
	if b {
		return 1 << bit
	}
	return 0
}
