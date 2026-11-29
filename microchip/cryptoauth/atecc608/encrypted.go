package atecc608

import (
	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/host"
)

const privWriteModeEncrypt = 0x40

// establishSessionKey performs the Nonce/GenDig sequence that makes TempKey a
// session key derived from encKey (stored in slot encKeyID), and mirrors it on
// the host. It must run inside a session.
func (d *Device[T, C, H]) establishSessionKey(s cryptoauth.Session[T, C], encKey [32]byte, encKeyID uint16, numIn [NumInSize]byte) (host.TempKey, error) {
	var tk host.TempKey

	randOut, err := nonceRand(s, numIn)
	if err != nil {
		return tk, err
	}
	if err = host.Nonce(d.sha, &tk, host.NonceModeSeedUpdate, 0, numIn[:], randOut[:]); err != nil {
		return tk, err
	}

	// OtherData makes GenDig behave the same whether or not the key has
	// SlotConfig.NoMac set, so SlotConfig need not be read.
	otherData := [4]byte{byte(cryptoauth.OpGenDig), host.GenDigZoneData, byte(encKeyID), byte(encKeyID >> 8)}
	if _, err = sexec(s, cryptoauth.OpGenDig, host.GenDigZoneData, encKeyID, otherData[:], nil); err != nil {
		return tk, err
	}

	err = host.GenDig(d.sha, &tk, &host.GenDigParams{
		Zone:        host.GenDigZoneData,
		KeyID:       encKeyID,
		StoredValue: encKey[:],
		OtherData:   otherData[:],
		Serial:      d.serial,
	})
	return tk, err
}

// ReadEncrypted reads a 32-byte block of a slot whose SlotConfig.EncryptRead
// is set. encKey is the value of the read key stored in slot encKeyID. numIn
// should be an unpredictable host value; it contributes to the session key.
func (d *Device[T, C, H]) ReadEncrypted(slot uint16, block uint8, encKey [32]byte, encKeyID uint16, numIn [NumInSize]byte) ([32]byte, error) {
	var out [32]byte
	if err := checkSlot(slot); err != nil {
		return out, err
	}
	err := d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		tk, err := d.establishSessionKey(s, encKey, encKeyID, numIn)
		if err != nil {
			return err
		}
		if err = readZone(s, cryptoauth.ZoneData, slot, block, 0, out[:]); err != nil {
			return err
		}
		for i := range out {
			out[i] ^= tk.Value[i]
		}
		return nil
	})
	if err != nil {
		return [32]byte{}, err
	}
	return out, nil
}

// WriteEncrypted writes a 32-byte block to a slot whose SlotConfig.WriteConfig
// requires encrypted writes. encKey is the value of the write key stored in
// slot encKeyID.
func (d *Device[T, C, H]) WriteEncrypted(slot uint16, block uint8, data [32]byte, encKey [32]byte, encKeyID uint16, numIn [NumInSize]byte) error {
	if err := checkSlot(slot); err != nil {
		return err
	}
	return d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		tk, err := d.establishSessionKey(s, encKey, encKeyID, numIn)
		if err != nil {
			return err
		}

		zone := cryptoauth.ZoneData | cryptoauth.ZoneReadWrite32
		addr, err := cryptoauth.Address(zone, slot, block, 0)
		if err != nil {
			return err
		}
		cipher, mac, err := host.WriteMAC(d.sha, &tk, uint8(zone), addr, d.serial, data)
		if err != nil {
			return err
		}

		var payload [64]byte
		copy(payload[:32], cipher[:])
		copy(payload[32:], mac[:])
		_, err = sexec(s, cryptoauth.OpWrite, uint8(zone), addr, payload[:], nil)
		return err
	})
}

// PrivWrite writes an ECC P-256 private key into slot. When writeKey is nil
// the key is written in the clear, which the device only permits before the
// data zone is locked. Otherwise the key is encrypted with a session key
// derived from *writeKey (stored in slot writeKeyID), as required once the
// data zone is locked.
func (d *Device[T, C, H]) PrivWrite(slot uint16, privKey [PrivateKeySize]byte, writeKeyID uint16, writeKey *[32]byte, numIn [NumInSize]byte) error {
	if err := checkSlot(slot); err != nil {
		return err
	}

	// The device expects 36 bytes: 4 zero pad bytes followed by the key.
	var plain [36]byte
	copy(plain[4:], privKey[:])

	return d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		var payload [36 + 32]byte
		mode := uint8(0)

		if writeKey == nil {
			copy(payload[:36], plain[:]) // The MAC is ignored for a clear write.
		} else {
			tk, err := d.establishSessionKey(s, *writeKey, writeKeyID, numIn)
			if err != nil {
				return err
			}
			cipher, mac, err := host.PrivWriteMAC(d.sha, &tk, privWriteModeEncrypt, slot, d.serial, plain)
			if err != nil {
				return err
			}
			copy(payload[:36], cipher[:])
			copy(payload[36:], mac[:])
			mode = privWriteModeEncrypt
		}

		_, err := sexec(s, cryptoauth.OpPrivWrite, mode, slot, payload[:], nil)
		return err
	})
}
