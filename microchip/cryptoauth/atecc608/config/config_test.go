package config

import "testing"

// sample holds bytes 16-127 of a configuration used by the TinyGo port's
// tests (Microchip-style TLS provisioning).
var sample = [112]byte{
	0xC0, 0x00, 0x00, 0x01, 0x8F, 0x20, 0xC4, 0x44, 0x87, 0x20, 0x87, 0x20, 0x8F, 0x0F, 0xC4, 0x00,
	0x9F, 0x0F, 0x82, 0x20, 0x0F, 0x0F, 0xC4, 0x44, 0x0F, 0x0F, 0x0F, 0x0F, 0x0F, 0x0F, 0x0F, 0x0F,
	0x0F, 0x0F, 0x0F, 0x0F, 0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0x00, 0x00, 0x00, 0xFF, 0xFF, 0xFF, 0xFF,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0x06, 0x40, 0x00, 0x00, 0x00, 0x00,
	0x33, 0x00, 0x1C, 0x00, 0x13, 0x00, 0x13, 0x00, 0x7C, 0x00, 0x18, 0x00, 0x3C, 0x00, 0x33, 0x00,
	0x3C, 0x00, 0x3C, 0x00, 0x3C, 0x00, 0x30, 0x00, 0x3C, 0x00, 0x3C, 0x00, 0x3C, 0x00, 0x30, 0x00,
}

func sampleZone() [Size]byte {
	var raw [Size]byte
	// Read-only header: serial, revision, AES and I2C enable.
	copy(raw[0:], []byte{0x01, 0x23, 0xAA, 0xBB, 0x00, 0x00, 0x60, 0x03, 0xCC, 0xDD, 0xEE, 0xFF, 0xEE, 0x01, 0x01, 0x00})
	copy(raw[16:], sample[:])
	// The sample carries 0xFF placeholders in the lock bytes; a factory
	// (unlocked) part reads 0x55.
	raw[OffsetLockValue] = Unlocked
	raw[OffsetLockConfig] = Unlocked
	return raw
}

func TestDecodeFields(t *testing.T) {
	c := Decode(sampleZone())

	if c.SerialNumber != [9]byte{0x01, 0x23, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF, 0xEE} {
		t.Fatalf("serial = %x", c.SerialNumber)
	}
	if c.Revision != [4]byte{0x00, 0x00, 0x60, 0x03} || !c.AESEnable || !c.I2CEnable {
		t.Fatal("header fields")
	}
	if c.I2CAddress != 0xC0 || !c.ChipMode.UserExtraAddIsI2CAddress || c.ChipMode.ClockDivider != ClockDividerM0 {
		t.Fatalf("I2C address/ChipMode: %#x %+v", c.I2CAddress, c.ChipMode)
	}

	// Slot 0: 0x208F -> ReadKey 0xF, IsSecret, WriteConfig 0x2.
	s0 := c.SlotConfigs[0]
	if s0.ReadKey != 0x0F || !s0.IsSecret || s0.EncryptRead || s0.WriteConfig != 0x2 || s0.WriteKey != 0 {
		t.Fatalf("slot 0 = %+v", s0)
	}
	// Slot 1: 0x44C4 -> ReadKey 4, EncryptRead, IsSecret, WriteKey 4, WriteConfig 4.
	s1 := c.SlotConfigs[1]
	if s1.ReadKey != 4 || !s1.EncryptRead || !s1.IsSecret || s1.WriteKey != 4 || s1.WriteConfig != 4 {
		t.Fatalf("slot 1 = %+v", s1)
	}

	// Key 0: 0x0033 -> Private, PubInfo, P256, Lockable.
	k0 := c.KeyConfigs[0]
	if !k0.Private || !k0.PubInfo || k0.KeyType != KeyTypeP256 || !k0.Lockable || k0.ReqRandom {
		t.Fatalf("key 0 = %+v", k0)
	}
	// Key 1: 0x001C -> SHA type, not private.
	if k1 := c.KeyConfigs[1]; k1.Private || k1.KeyType != KeyTypeSHA {
		t.Fatalf("key 1 = %+v", k1)
	}
	// Key 4: 0x007C -> SHA type, Lockable, ReqRandom.
	if k4 := c.KeyConfigs[4]; k4.KeyType != KeyTypeSHA || !k4.Lockable || !k4.ReqRandom {
		t.Fatalf("key 4 = %+v", k4)
	}
	// Key 5: 0x0018 -> AES type.
	if k5 := c.KeyConfigs[5]; k5.KeyType != KeyTypeAES {
		t.Fatalf("key 5 = %+v", k5)
	}

	// ChipOptions 0x4006: IO protection enabled, KDF AES enabled, IO key slot 4.
	o := c.ChipOptions
	if o.PowerOnSelfTest || !o.IOProtectionKeyEnable || !o.KDFAESEnable || o.IOProtectionKey != 4 || o.ECDHProtection != OutputClear {
		t.Fatalf("chip options = %+v", o)
	}

	if c.ConfigLocked() || c.DataLocked() || c.SlotLocked != 0xFFFF {
		t.Fatal("sample zone should be unlocked")
	}
}

func TestRoundTrip(t *testing.T) {
	raw := sampleZone()
	c := Decode(raw)
	if got := c.Encode(raw); got != raw {
		t.Fatalf("round trip changed the zone:\n got %x\nwant %x", got, raw)
	}

	// Every byte value of the fields with reserved bits survives a round trip.
	for v := 0; v < 256; v++ {
		r := raw
		r[OffsetCountMatch] = byte(v)
		r[OffsetVolatileKey] = byte(v)
		r[OffsetSecureBoot] = byte(v)
		r[OffsetChipOptions] = byte(v)
		r[OffsetKeyConfig+1] = byte(v)
		c := Decode(r)
		if got := c.Encode(r); got != r {
			t.Fatalf("value %#02x not preserved", v)
		}
	}
}

func TestEncodeChanges(t *testing.T) {
	raw := sampleZone()
	c := Decode(raw)

	c.ChipMode.ClockDivider = ClockDividerM2
	c.ChipMode.WatchdogLong = true
	c.KeyConfigs[2] = KeyConfig{Private: true, PubInfo: true, KeyType: KeyTypeP256}
	c.SlotConfigs[2] = SlotConfig{ReadKey: 0x2, IsSecret: true, WriteConfig: 0x2}

	out := c.Encode(raw)
	if out[OffsetChipMode] != 0x68|0x04|0x01 {
		t.Fatalf("ChipMode = %#02x", out[OffsetChipMode])
	}
	if out[OffsetKeyConfig+4] != 0x13 || out[OffsetKeyConfig+5] != 0x00 {
		t.Fatalf("KeyConfig[2] = %x", out[OffsetKeyConfig+4:OffsetKeyConfig+6])
	}
	if out[OffsetSlotConfig+4] != 0x82 || out[OffsetSlotConfig+5] != 0x20 {
		t.Fatalf("SlotConfig[2] = %x", out[OffsetSlotConfig+4:OffsetSlotConfig+6])
	}
	// Read-only bytes are untouched.
	for i := 0; i < FirstWritable; i++ {
		if out[i] != raw[i] {
			t.Fatalf("read-only byte %d changed", i)
		}
	}
}
