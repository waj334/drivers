package atecc608

import (
	"pkg.si-go.dev/chip/core/hal/crc"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/host"
)

// Nonce modes and targets.
const (
	NonceModeSeedUpdate   uint8 = 0x00
	NonceModeNoSeedUpdate uint8 = 0x01
	NonceModePassthrough  uint8 = 0x03
	NonceModeInputLen64   uint8 = 0x20

	NonceTargetTempKey   uint8 = 0x00
	NonceTargetMsgDigBuf uint8 = 0x40
	NonceTargetAltKeyBuf uint8 = 0x80
)

// GenKey modes.
const (
	genKeyModePublic       = 0x00
	genKeyModePrivate      = 0x04
	genKeyModeDigest       = 0x08
	genKeyModePubKeyDigest = 0x10
)

// Sign modes.
const (
	signModeInternal       = 0x00
	signModeInvalidate     = 0x01
	signModeSourceMsgDig   = 0x20
	signModeIncludeSerial  = 0x40
	signModeExternal       = 0x80
	verifyModeStored       = 0x00
	verifyModeExternal     = 0x02
	verifyModeSourceMsgDig = 0x20
	verifyKeyP256          = 0x0004
)

// ECDH modes.
const (
	ecdhModeSourceSlot    = 0x00
	ecdhModeSourceTempKey = 0x01
	ecdhModeOutputEnc     = 0x02
	ecdhModeCopyOutput    = 0x0C
)

// Random returns 32 random bytes from the device RNG and updates the RNG
// seed. Before the configuration zone is locked the device returns a fixed
// test pattern (FF FF 00 00 ...).
func (d *Device[T, C, H]) Random() ([32]byte, error) {
	var out [32]byte
	n, err := d.exec(cryptoauth.OpRandom, 0, 0, nil, out[:])
	if err == nil && n != len(out) {
		err = cryptoauth.ErrRxFail
	}
	return out, err
}

// Read fills p with random bytes, implementing io.Reader.
func (d *Device[T, C, H]) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		r, err := d.Random()
		if err != nil {
			return n, err
		}
		n += copy(p[n:], r[:])
	}
	return n, nil
}

// NonceLoad loads a 32- or 64-byte value into TempKey, the message digest
// buffer or the alternate key buffer (pass-through Nonce).
func (d *Device[T, C, H]) NonceLoad(target uint8, value []byte) error {
	return d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		return nonceLoad(s, target, value)
	})
}

func nonceLoad[T cryptoauth.Transport, C crc.CRC](s cryptoauth.Session[T, C], target uint8, value []byte) error {
	mode := NonceModePassthrough | target&0xC0
	switch len(value) {
	case 32:
	case 64:
		mode |= NonceModeInputLen64
	default:
		return cryptoauth.ErrBadParam
	}
	_, err := sexec(s, cryptoauth.OpNonce, mode, 0, value, nil)
	return err
}

// NonceRand executes a random Nonce with host input numIn and returns the
// device's 32-byte random output. TempKey becomes SHA-256(RandOut || NumIn ||
// 0x16 || mode || 0x00); see host.Nonce.
func (d *Device[T, C, H]) NonceRand(numIn [NumInSize]byte) ([32]byte, error) {
	var out [32]byte
	err := d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		var err error
		out, err = nonceRand(s, numIn)
		return err
	})
	return out, err
}

func nonceRand[T cryptoauth.Transport, C crc.CRC](s cryptoauth.Session[T, C], numIn [NumInSize]byte) ([32]byte, error) {
	var out [32]byte
	n, err := sexec(s, cryptoauth.OpNonce, NonceModeSeedUpdate, 0, numIn[:], out[:])
	if err == nil && n != len(out) {
		err = cryptoauth.ErrRxFail
	}
	return out, err
}

// GenDig executes GenDig, combining TempKey with the value at zone/keyID.
// otherData is empty, 4 bytes (NoMac keys) or 32 bytes (shared nonce).
func (d *Device[T, C, H]) GenDig(zone uint8, keyID uint16, otherData []byte) error {
	_, err := d.exec(cryptoauth.OpGenDig, zone, keyID, otherData, nil)
	return err
}

// GenKey generates a new ECC P-256 private key in slot (or in TempKey with
// TempKeyID) and returns its public key (X || Y).
func (d *Device[T, C, H]) GenKey(slot uint16) ([PublicKeySize]byte, error) {
	return d.genKey(genKeyModePrivate, slot)
}

// PublicKey computes the public key of the private key stored in slot.
func (d *Device[T, C, H]) PublicKey(slot uint16) ([PublicKeySize]byte, error) {
	return d.genKey(genKeyModePublic, slot)
}

func (d *Device[T, C, H]) genKey(mode uint8, slot uint16) ([PublicKeySize]byte, error) {
	var key [PublicKeySize]byte
	if slot != TempKeyID {
		if err := checkSlot(slot); err != nil {
			return key, err
		}
	}
	n, err := d.exec(cryptoauth.OpGenKey, mode, slot, nil, key[:])
	if err == nil && n != len(key) {
		err = cryptoauth.ErrRxFail
	}
	return key, err
}

// Sign signs a 32-byte digest with the private key in slot and returns the
// raw signature (R || S).
func (d *Device[T, C, H]) Sign(slot uint16, digest [DigestSize]byte) ([SignatureSize]byte, error) {
	var sig [SignatureSize]byte
	if err := checkSlot(slot); err != nil {
		return sig, err
	}
	err := d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		// Update the RNG seed, as cryptoauthlib does before an external sign.
		var r [32]byte
		if _, err := sexec(s, cryptoauth.OpRandom, 0, 0, nil, r[:]); err != nil {
			return err
		}
		if err := nonceLoad(s, NonceTargetMsgDigBuf, digest[:]); err != nil {
			return err
		}
		n, err := sexec(s, cryptoauth.OpSign, signModeExternal|signModeSourceMsgDig, slot, nil, sig[:])
		if err == nil && n != len(sig) {
			err = cryptoauth.ErrRxFail
		}
		return err
	})
	return sig, err
}

// SignInternal signs an internally generated message (for example to attest a
// key generated by GenKey). invalidate and includeSerial set the corresponding
// Sign mode bits.
func (d *Device[T, C, H]) SignInternal(slot uint16, invalidate, includeSerial bool) ([SignatureSize]byte, error) {
	var sig [SignatureSize]byte
	if err := checkSlot(slot); err != nil {
		return sig, err
	}
	mode := uint8(signModeInternal)
	if invalidate {
		mode |= signModeInvalidate
	}
	if includeSerial {
		mode |= signModeIncludeSerial
	}
	n, err := d.exec(cryptoauth.OpSign, mode, slot, nil, sig[:])
	if err == nil && n != len(sig) {
		err = cryptoauth.ErrRxFail
	}
	return sig, err
}

// VerifyExternal verifies a signature over digest with the given public key.
// A signature mismatch is reported as false with a nil error.
func (d *Device[T, C, H]) VerifyExternal(digest [DigestSize]byte, sig [SignatureSize]byte, pubKey [PublicKeySize]byte) (bool, error) {
	var data [SignatureSize + PublicKeySize]byte
	copy(data[:SignatureSize], sig[:])
	copy(data[SignatureSize:], pubKey[:])
	return d.verify(verifyModeExternal|verifyModeSourceMsgDig, verifyKeyP256, digest, data[:])
}

// VerifyStored verifies a signature over digest with the public key stored in
// slot.
func (d *Device[T, C, H]) VerifyStored(digest [DigestSize]byte, sig [SignatureSize]byte, slot uint16) (bool, error) {
	if err := checkSlot(slot); err != nil {
		return false, err
	}
	return d.verify(verifyModeStored|verifyModeSourceMsgDig, slot, digest, sig[:])
}

func (d *Device[T, C, H]) verify(mode uint8, keyID uint16, digest [DigestSize]byte, data []byte) (bool, error) {
	verified := false
	err := d.dev.Do(func(s cryptoauth.Session[T, C]) error {
		if err := nonceLoad(s, NonceTargetMsgDigBuf, digest[:]); err != nil {
			return err
		}
		_, err := sexec(s, cryptoauth.OpVerify, mode, keyID, data, nil)
		if cryptoauth.IsVerifyFailure(err) {
			return nil
		}
		verified = err == nil
		return err
	})
	return verified, err
}

// ECDH computes the shared secret between the private key in slot and pubKey
// and returns it in the clear. The slot's configuration must permit clear
// output (ChipOptions ECDH protection bits and SlotConfig).
func (d *Device[T, C, H]) ECDH(slot uint16, pubKey [PublicKeySize]byte) ([32]byte, error) {
	var pms [32]byte
	if err := checkSlot(slot); err != nil {
		return pms, err
	}
	n, err := d.exec(cryptoauth.OpECDH, ecdhModeSourceSlot, slot, pubKey[:], pms[:])
	if err == nil {
		switch n {
		case len(pms):
		case 1:
			// The slot's configuration stored the secret in slot|1 instead.
			err = ErrSecretNotOutput
		default:
			err = cryptoauth.ErrRxFail
		}
	}
	return pms, err
}

// GenKeyTempKey generates an ephemeral private key in TempKey and returns its
// public key. Use ECDHTempKey to complete an ephemeral key agreement.
func (d *Device[T, C, H]) GenKeyTempKey() ([PublicKeySize]byte, error) {
	return d.genKey(genKeyModePrivate, TempKeyID)
}

// ECDHTempKey computes the shared secret between the ephemeral private key in
// TempKey and pubKey.
func (d *Device[T, C, H]) ECDHTempKey(pubKey [PublicKeySize]byte) ([32]byte, error) {
	var pms [32]byte
	n, err := d.exec(cryptoauth.OpECDH, ecdhModeSourceTempKey|ecdhModeCopyOutput, 0, pubKey[:], pms[:])
	if err == nil && n != len(pms) {
		err = cryptoauth.ErrRxFail
	}
	return pms, err
}

// ECDHIOProtected computes the shared secret for the key in slot (or TempKey
// when slot is TempKeyID) with the output encrypted by the IO protection key,
// and decrypts it with ioKey.
func (d *Device[T, C, H]) ECDHIOProtected(slot uint16, pubKey [PublicKeySize]byte, ioKey [32]byte) ([32]byte, error) {
	var pms [32]byte
	mode := uint8(ecdhModeOutputEnc | ecdhModeCopyOutput)
	keyID := slot
	if slot == TempKeyID {
		mode |= ecdhModeSourceTempKey
		keyID = 0
	} else if err := checkSlot(slot); err != nil {
		return pms, err
	}

	var resp [64]byte
	n, err := d.exec(cryptoauth.OpECDH, mode, keyID, pubKey[:], resp[:])
	if err != nil {
		return pms, err
	}
	if n != len(resp) {
		return pms, cryptoauth.ErrRxFail
	}
	copy(pms[:], resp[:32])
	if err = host.IODecrypt(d.sha, ioKey, resp[32:], pms[:]); err != nil {
		return [32]byte{}, err
	}
	return pms, nil
}
