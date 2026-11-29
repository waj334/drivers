package atecc608

import (
	"encoding/binary"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/host"
)

const (
	counterModeRead      = 0x00
	counterModeIncrement = 0x01

	// CounterMax is the largest value of a monotonic counter.
	CounterMax = 2097151

	aesModeEncrypt      = 0x00
	aesModeDecrypt      = 0x01
	aesModeGFM          = 0x03
	aesModeKeyBlockPos  = 6
	aesModeKeyBlockMask = 0xC0

	// AESBlockSize is the AES block size.
	AESBlockSize = 16
)

// SelfTest modes.
const (
	SelfTestRNG             uint8 = 0x01
	SelfTestECDSASignVerify uint8 = 0x04
	SelfTestECDH            uint8 = 0x08
	SelfTestAES             uint8 = 0x10
	SelfTestSHA             uint8 = 0x20
	SelfTestAll             uint8 = 0x3B
	selfTestCount                 = 0
	selfTestParam2                = 0
)

// KDF modes.
const (
	KDFSourceTempKey    uint8 = 0x00
	KDFSourceTempKeyUp  uint8 = 0x01
	KDFSourceSlot       uint8 = 0x02
	KDFSourceAltKeyBuf  uint8 = 0x03
	KDFTargetTempKey    uint8 = 0x00
	KDFTargetTempKeyUp  uint8 = 0x04
	KDFTargetSlot       uint8 = 0x08
	KDFTargetAltKeyBuf  uint8 = 0x0C
	KDFTargetOutput     uint8 = 0x10
	KDFTargetOutputEnc  uint8 = 0x14
	KDFAlgorithmPRF     uint8 = 0x00
	KDFAlgorithmAES     uint8 = 0x20
	KDFAlgorithmHKDF    uint8 = 0x40
	kdfAlgorithmMask    uint8 = 0x60
	kdfTargetMask       uint8 = 0x1C
	kdfMaxMessage             = 128
	kdfMaxOutput              = 64
	kdfOutputNonceBytes       = 32
	maxKDFData                = 4 + kdfMaxMessage
)

// SecureBoot modes.
const (
	SecureBootFull      uint8 = 0x05
	SecureBootFullStore uint8 = 0x06
	SecureBootFullCopy  uint8 = 0x07
)

// CounterRead returns the value of monotonic counter id (0 or 1).
func (d *Device[T, C, H]) CounterRead(id uint16) (uint32, error) {
	return d.counter(counterModeRead, id)
}

// CounterIncrement increments monotonic counter id (0 or 1) and returns the
// new value.
func (d *Device[T, C, H]) CounterIncrement(id uint16) (uint32, error) {
	return d.counter(counterModeIncrement, id)
}

func (d *Device[T, C, H]) counter(mode uint8, id uint16) (uint32, error) {
	if id > 1 {
		return 0, cryptoauth.ErrBadParam
	}
	var out [4]byte
	n, err := d.exec(cryptoauth.OpCounter, mode, id, nil, out[:])
	if err == nil && n != len(out) {
		err = cryptoauth.ErrRxFail
	}
	return binary.LittleEndian.Uint32(out[:]), err
}

// AESEncrypt encrypts one block with the AES key at keyBlock (0-3) of slot
// (or TempKey with TempKeyID).
func (d *Device[T, C, H]) AESEncrypt(slot uint16, keyBlock uint8, in [AESBlockSize]byte) ([AESBlockSize]byte, error) {
	return d.aes(aesModeEncrypt, slot, keyBlock, in)
}

// AESDecrypt decrypts one block with the AES key at keyBlock (0-3) of slot.
func (d *Device[T, C, H]) AESDecrypt(slot uint16, keyBlock uint8, in [AESBlockSize]byte) ([AESBlockSize]byte, error) {
	return d.aes(aesModeDecrypt, slot, keyBlock, in)
}

// AESGFM computes the Galois-field multiply of h and input (the GHASH step of
// AES-GCM).
func (d *Device[T, C, H]) AESGFM(h, input [AESBlockSize]byte) ([AESBlockSize]byte, error) {
	var data [2 * AESBlockSize]byte
	copy(data[:AESBlockSize], h[:])
	copy(data[AESBlockSize:], input[:])
	var out [AESBlockSize]byte
	n, err := d.exec(cryptoauth.OpAES, aesModeGFM, 0, data[:], out[:])
	if err == nil && n != len(out) {
		err = cryptoauth.ErrRxFail
	}
	return out, err
}

func (d *Device[T, C, H]) aes(mode uint8, slot uint16, keyBlock uint8, in [AESBlockSize]byte) ([AESBlockSize]byte, error) {
	var out [AESBlockSize]byte
	if keyBlock > 3 {
		return out, cryptoauth.ErrBadParam
	}
	mode |= (keyBlock << aesModeKeyBlockPos) & aesModeKeyBlockMask
	n, err := d.exec(cryptoauth.OpAES, mode, slot, in[:], out[:])
	if err == nil && n != len(out) {
		err = cryptoauth.ErrRxFail
	}
	return out, err
}

// KDF executes the KDF command. details is the 4-byte KDF details word and
// message its input (16 bytes for the AES algorithm, otherwise up to 128
// bytes whose length is encoded in details[31:24] by the caller). The output
// (up to 64 bytes when the target is the output buffer) is written to out and
// its length returned. For KDFTargetOutputEnc pass the IO protection key in
// ioKey to decrypt the result; it is ignored otherwise.
func (d *Device[T, C, H]) KDF(mode uint8, keyID uint16, details uint32, message []byte, out []byte, ioKey *[32]byte) (int, error) {
	msgLen := int(details >> 24)
	if mode&kdfAlgorithmMask == KDFAlgorithmAES {
		msgLen = AESBlockSize
	}
	if msgLen > kdfMaxMessage || len(message) < msgLen {
		return 0, cryptoauth.ErrBadParam
	}

	var data [maxKDFData]byte
	binary.LittleEndian.PutUint32(data[:4], details)
	copy(data[4:], message[:msgLen])

	var resp [kdfMaxOutput + kdfOutputNonceBytes]byte
	n, err := d.exec(cryptoauth.OpKDF, mode, keyID, data[:4+msgLen], resp[:])
	if err != nil {
		return 0, err
	}
	if n == 1 {
		// Status only: the result went to a slot or TempKey.
		return 0, nil
	}

	if mode&kdfTargetMask == KDFTargetOutputEnc {
		if ioKey == nil || n < kdfOutputNonceBytes {
			return 0, cryptoauth.ErrBadParam
		}
		dataLen := n - kdfOutputNonceBytes
		if err = host.IODecrypt(d.sha, *ioKey, resp[dataLen:n], resp[:dataLen]); err != nil {
			return 0, err
		}
		n = dataLen
	}

	if len(out) < n {
		return 0, cryptoauth.ErrSmallBuffer
	}
	return copy(out, resp[:n]), nil
}

// SelfTest runs the self tests selected by mode and reports whether they
// passed. A failing self test leaves the device in failure mode until the
// test passes again.
func (d *Device[T, C, H]) SelfTest(mode uint8) (bool, error) {
	var out [1]byte
	_, err := d.exec(cryptoauth.OpSelfTest, mode, selfTestParam2, nil, out[:])
	if err == cryptoauth.StatusSelfTestError {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return out[0] == 0, nil
}

// SecureBoot validates a firmware digest with the secure boot configuration
// (SecureBootFull: digest and signature; SecureBootFullStore: digest and
// signature, storing the digest; SecureBootFullCopy: digest checked against
// the stored one). signature is required except for SecureBootFullCopy.
// Encrypted digests and MAC output (IO protection) are not supported.
func (d *Device[T, C, H]) SecureBoot(mode uint8, digest [DigestSize]byte, signature *[SignatureSize]byte) error {
	var data [DigestSize + SignatureSize]byte
	copy(data[:DigestSize], digest[:])
	n := DigestSize
	if signature != nil {
		copy(data[DigestSize:], signature[:])
		n += SignatureSize
	} else if mode != SecureBootFullCopy {
		return cryptoauth.ErrBadParam
	}
	_, err := d.exec(cryptoauth.OpSecureBoot, mode&0x07, 0, data[:n], nil)
	return err
}
