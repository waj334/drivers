package atecc608

import "pkg.si-go.dev/drivers/microchip/cryptoauth"

const (
	shaModeStart     = 0x00
	shaModeUpdate    = 0x01
	shaModeEnd       = 0x02
	shaModeHMACStart = 0x04
	shaModeHMACEnd   = 0x02 // ATECC608 uses End for HMAC completion.

	// SHA digest targets (bits 7..6 of the SHA mode).
	SHATargetTempKey   uint8 = 0x00
	SHATargetMsgDigBuf uint8 = 0x40
	SHATargetOutput    uint8 = 0xC0

	shaBlockSize = 64
)

// SHA256 hashes data on the device and returns the digest.
func (d *Device[T, C, H]) SHA256(data []byte) ([DigestSize]byte, error) {
	return d.shaRun(shaModeStart, 0, shaModeEnd, data)
}

// HMAC computes HMAC-SHA256 of data with the key stored in slot. target
// selects where the device also stores the result (SHATargetOutput keeps it
// in the output only).
func (d *Device[T, C, H]) HMAC(slot uint16, data []byte, target uint8) ([DigestSize]byte, error) {
	if err := checkSlot(slot); err != nil {
		return [DigestSize]byte{}, err
	}
	return d.shaRun(shaModeHMACStart, slot, shaModeHMACEnd|target&0xC0, data)
}

func (d *Device[T, C, H]) shaRun(startMode uint8, startParam uint16, endMode uint8, data []byte) ([DigestSize]byte, error) {
	var digest [DigestSize]byte
	err := d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		if _, err := sexec(s, cryptoauth.OpSHA, startMode, startParam, nil, nil); err != nil {
			return err
		}
		for len(data) >= shaBlockSize {
			if _, err := sexec(s, cryptoauth.OpSHA, shaModeUpdate, shaBlockSize, data[:shaBlockSize], nil); err != nil {
				return err
			}
			data = data[shaBlockSize:]
		}
		n, err := sexec(s, cryptoauth.OpSHA, endMode, uint16(len(data)), data, digest[:])
		if err == nil && n != len(digest) {
			err = cryptoauth.ErrRxFail
		}
		return err
	})
	return digest, err
}

// MAC computes a SHA-256 MAC over a key and a challenge (or TempKey, per
// mode) and returns the 32-byte digest. challenge may be nil for modes that
// take the message from TempKey.
func (d *Device[T, C, H]) MAC(mode uint8, keyID uint16, challenge []byte) ([DigestSize]byte, error) {
	var digest [DigestSize]byte
	if challenge != nil && len(challenge) != 32 {
		return digest, cryptoauth.ErrBadParam
	}
	n, err := d.exec(cryptoauth.OpMAC, mode, keyID, challenge, digest[:])
	if err == nil && n != len(digest) {
		err = cryptoauth.ErrRxFail
	}
	return digest, err
}

// CheckMac verifies a MAC computed by a client. challenge and response are 32
// bytes; otherData is the 13 bytes of command data the client used. A
// mismatch is reported as false with a nil error.
func (d *Device[T, C, H]) CheckMac(mode uint8, keyID uint16, challenge, response [32]byte, otherData [13]byte) (bool, error) {
	var data [32 + 32 + 13]byte
	copy(data[0:32], challenge[:])
	copy(data[32:64], response[:])
	copy(data[64:77], otherData[:])
	_, err := d.exec(cryptoauth.OpCheckMac, mode, keyID, data[:], nil)
	if cryptoauth.IsVerifyFailure(err) {
		return false, nil
	}
	return err == nil, err
}

// DeriveKey derives a new key in targetKey from its parent key and TempKey.
// mac is required (32 bytes) when the target's configuration demands an
// authorizing MAC, and nil otherwise.
func (d *Device[T, C, H]) DeriveKey(mode uint8, targetKey uint16, mac []byte) error {
	if mac != nil && len(mac) != 32 {
		return cryptoauth.ErrBadParam
	}
	_, err := d.exec(cryptoauth.OpDeriveKey, mode, targetKey, mac, nil)
	return err
}
