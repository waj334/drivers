package atecc608

import (
	"pkg.si-go.dev/chip/core/hal/crc"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
)

const (
	lockZoneConfig   = 0x00
	lockZoneData     = 0x01
	lockZoneDataSlot = 0x02
	lockZoneNoCRC    = 0x80

	updateModeUserExtra    = 0x00
	updateModeUserExtraAdd = 0x01
	updateModeDecCounter   = 0x02
)

// ReadZone reads one 4-byte word (len(out) == 4) or one 32-byte block
// (len(out) == 32) from a zone. For the data zone slot selects the slot; block
// and offset (word within the block) select the location.
func (d *Device[T, C, H]) ReadZone(zone cryptoauth.Zone, slot uint16, block, offset uint8, out []byte) error {
	return d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		return readZone(s, zone, slot, block, offset, out)
	})
}

// readZone is ReadZone within a session, so it can follow commands whose
// volatile state (TempKey) it depends on, as in an encrypted read.
func readZone[T cryptoauth.Transport, C crc.CRC](s cryptoauth.Session[T, C], zone cryptoauth.Zone, slot uint16, block, offset uint8, out []byte) error {
	switch len(out) {
	case cryptoauth.WordSize:
	case cryptoauth.BlockSize:
		zone |= cryptoauth.ZoneReadWrite32
	default:
		return cryptoauth.ErrBadParam
	}
	addr, err := cryptoauth.Address(zone, slot, block, offset)
	if err != nil {
		return err
	}
	n, err := sexec(s, cryptoauth.OpRead, uint8(zone), addr, nil, out)
	if err == nil && n != len(out) {
		err = cryptoauth.ErrRxFail
	}
	return err
}

// ReadBytes reads len(out) bytes starting at byte offset of a zone (or data
// slot), using 32-byte reads where possible.
func (d *Device[T, C, H]) ReadBytes(zone cryptoauth.Zone, slot uint16, offset int, out []byte) error {
	size, err := cryptoauth.ZoneSize(cryptoauth.ATECC608, zone, slot)
	if err != nil {
		return err
	}
	if offset < 0 || offset+len(out) > size {
		return cryptoauth.ErrBadParam
	}

	var buf [cryptoauth.BlockSize]byte
	pos := offset
	for done := 0; done < len(out); {
		block := pos / cryptoauth.BlockSize
		inBlock := pos % cryptoauth.BlockSize

		var chunk []byte
		var start int
		if (block+1)*cryptoauth.BlockSize <= size {
			if err = d.ReadZone(zone, slot, uint8(block), 0, buf[:]); err != nil {
				return err
			}
			chunk, start = buf[:], inBlock
		} else {
			word := inBlock / cryptoauth.WordSize
			if err = d.ReadZone(zone, slot, uint8(block), uint8(word), buf[:cryptoauth.WordSize]); err != nil {
				return err
			}
			chunk, start = buf[:cryptoauth.WordSize], pos%cryptoauth.WordSize
		}

		n := copy(out[done:], chunk[start:])
		done += n
		pos += n
	}
	return nil
}

// WriteZone writes one 4-byte word or one 32-byte block (unencrypted, no MAC).
func (d *Device[T, C, H]) WriteZone(zone cryptoauth.Zone, slot uint16, block, offset uint8, data []byte) error {
	switch len(data) {
	case cryptoauth.WordSize:
	case cryptoauth.BlockSize:
		zone |= cryptoauth.ZoneReadWrite32
	default:
		return cryptoauth.ErrBadParam
	}
	addr, err := cryptoauth.Address(zone, slot, block, offset)
	if err != nil {
		return err
	}
	_, err = d.exec(cryptoauth.OpWrite, uint8(zone), addr, data, nil)
	return err
}

// WriteBytes writes data at byte offset of a zone (or data slot). offset and
// len(data) must be multiples of 4. In the config zone the word holding
// UserExtra, UserExtraAdd and the lock bytes (offsets 84-87) is skipped; use
// UpdateExtra and the Lock functions to change those.
func (d *Device[T, C, H]) WriteBytes(zone cryptoauth.Zone, slot uint16, offset int, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if offset < 0 || offset%cryptoauth.WordSize != 0 || len(data)%cryptoauth.WordSize != 0 {
		return cryptoauth.ErrBadParam
	}
	size, err := cryptoauth.ZoneSize(cryptoauth.ATECC608, zone, slot)
	if err != nil {
		return err
	}
	if offset+len(data) > size {
		return cryptoauth.ErrBadParam
	}

	isConfig := zone&0x03 == cryptoauth.ZoneConfig
	block := offset / cryptoauth.BlockSize
	word := (offset % cryptoauth.BlockSize) / cryptoauth.WordSize
	for idx := 0; idx < len(data); {
		if word == 0 && len(data)-idx >= cryptoauth.BlockSize && !(isConfig && block == 2) {
			if err = d.WriteZone(zone, slot, uint8(block), 0, data[idx:idx+cryptoauth.BlockSize]); err != nil {
				return err
			}
			idx += cryptoauth.BlockSize
			block++
			continue
		}

		if !(isConfig && block == 2 && word == 5) {
			if err = d.WriteZone(zone, slot, uint8(block), uint8(word), data[idx:idx+cryptoauth.WordSize]); err != nil {
				return err
			}
		}
		idx += cryptoauth.WordSize
		word++
		if word == cryptoauth.BlockSize/cryptoauth.WordSize {
			block++
			word = 0
		}
	}
	return nil
}

// ReadConfigZone reads the full 128-byte configuration zone.
func (d *Device[T, C, H]) ReadConfigZone() ([ConfigZoneSize]byte, error) {
	var cfg [ConfigZoneSize]byte
	err := d.ReadBytes(cryptoauth.ZoneConfig, 0, 0, cfg[:])
	return cfg, err
}

// WriteConfigZone writes the writable part of the configuration zone
// (bytes 16-127) and UserExtra/UserExtraAdd from cfg. The config zone must
// not be locked.
func (d *Device[T, C, H]) WriteConfigZone(cfg [ConfigZoneSize]byte) error {
	if err := d.WriteBytes(cryptoauth.ZoneConfig, 0, 16, cfg[16:]); err != nil {
		return err
	}
	if err := d.UpdateExtra(updateModeUserExtra, uint16(cfg[offsetUserExtra])); err != nil {
		return err
	}
	if err := d.UpdateExtra(updateModeUserExtraAdd, uint16(cfg[offsetUserExtra+1])); err != nil {
		return err
	}
	// Refresh the clock divider in case ChipMode changed.
	d.dev.SetClockDivider(cfg[offsetChipMode])
	return nil
}

// UpdateExtra executes the UpdateExtra command (mode 0: UserExtra, 1:
// UserExtraAdd, 2: decrement the limited-use counter of slot value).
func (d *Device[T, C, H]) UpdateExtra(mode uint8, value uint16) error {
	_, err := d.exec(cryptoauth.OpUpdateExtra, mode, value, nil, nil)
	return err
}

func (d *Device[T, C, H]) lockWord() ([4]byte, error) {
	var w [4]byte
	err := d.ReadZone(cryptoauth.ZoneConfig, 0, 2, 5, w[:]) // Bytes 84-87.
	return w, err
}

// IsConfigLocked reports whether the configuration zone is locked.
func (d *Device[T, C, H]) IsConfigLocked() (bool, error) {
	w, err := d.lockWord()
	return w[offsetLockConfig-offsetUserExtra] != lockUnlocked, err
}

// IsDataLocked reports whether the data and OTP zones are locked.
func (d *Device[T, C, H]) IsDataLocked() (bool, error) {
	w, err := d.lockWord()
	return w[offsetLockValue-offsetUserExtra] != lockUnlocked, err
}

// IsSlotLocked reports whether an individual data slot is locked.
func (d *Device[T, C, H]) IsSlotLocked(slot uint16) (bool, error) {
	if err := checkSlot(slot); err != nil {
		return false, err
	}
	var w [4]byte
	if err := d.ReadZone(cryptoauth.ZoneConfig, 0, 2, 6, w[:]); err != nil { // Bytes 88-91.
		return false, err
	}
	bits := uint16(w[0]) | uint16(w[1])<<8
	return bits&(1<<slot) == 0, nil
}

// LockConfigZone permanently locks the configuration zone without a CRC
// check. This cannot be undone.
func (d *Device[T, C, H]) LockConfigZone() error {
	return d.lock(lockZoneConfig|lockZoneNoCRC, 0)
}

// LockConfigZoneCRC permanently locks the configuration zone if its contents
// match crc (cryptoauth.CRC16Value of the 128-byte zone). This cannot be
// undone.
func (d *Device[T, C, H]) LockConfigZoneCRC(crc uint16) error {
	return d.lock(lockZoneConfig, crc)
}

// LockDataZone permanently locks the data and OTP zones without a CRC check.
// This cannot be undone.
func (d *Device[T, C, H]) LockDataZone() error {
	return d.lock(lockZoneData|lockZoneNoCRC, 0)
}

// LockDataZoneCRC permanently locks the data and OTP zones if their contents
// match crc. This cannot be undone.
func (d *Device[T, C, H]) LockDataZoneCRC(crc uint16) error {
	return d.lock(lockZoneData, crc)
}

// LockSlot permanently locks one data slot (its KeyConfig.Lockable bit must
// be set). This cannot be undone.
func (d *Device[T, C, H]) LockSlot(slot uint16) error {
	if err := checkSlot(slot); err != nil {
		return err
	}
	return d.lock(uint8(lockZoneDataSlot|slot<<2), 0)
}

func (d *Device[T, C, H]) lock(mode uint8, summary uint16) error {
	_, err := d.exec(cryptoauth.OpLock, mode, summary, nil, nil)
	return err
}

// ReadPublicKey reads an ECC P-256 public key stored in a data slot (slots
// 8-15). The slot holds X and Y each preceded by 4 pad bytes.
func (d *Device[T, C, H]) ReadPublicKey(slot uint16) ([PublicKeySize]byte, error) {
	var key [PublicKeySize]byte
	if slot < 8 || slot >= SlotCount {
		return key, cryptoauth.ErrBadParam
	}
	var raw [72]byte
	if err := d.ReadBytes(cryptoauth.ZoneData, slot, 0, raw[:]); err != nil {
		return key, err
	}
	copy(key[0:32], raw[4:36])
	copy(key[32:64], raw[40:72])
	return key, nil
}

// WritePublicKey stores an ECC P-256 public key (X || Y) in a data slot
// (slots 8-15) using the device's padded layout.
func (d *Device[T, C, H]) WritePublicKey(slot uint16, key [PublicKeySize]byte) error {
	if slot < 8 || slot >= SlotCount {
		return cryptoauth.ErrBadParam
	}
	var raw [72]byte
	copy(raw[4:36], key[0:32])
	copy(raw[40:72], key[32:64])
	return d.WriteBytes(cryptoauth.ZoneData, slot, 0, raw[:])
}
