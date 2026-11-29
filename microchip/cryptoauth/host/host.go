// Package host implements the host-side computations of the Microchip
// CryptoAuthentication protocol (the "atcah" helpers of cryptoauthlib): TempKey
// tracking for Nonce and GenDig, write and PrivWrite authorization MACs, and IO
// protection decryption. They let a host mirror what the device computes
// internally so that encrypted reads and writes can be performed.
//
// Every function takes the SHA-256 implementation as a type parameter, so a
// hardware hash unit can replace hash.Software without dispatch cost.
package host

import "pkg.si-go.dev/chip/core/hal/hash"

// Opcodes and zones referenced by host-side message construction.
const (
	opNonce     = 0x16
	opGenDig    = 0x15
	opWrite     = 0x12
	opPrivWrite = 0x46

	// GenDig zones.
	GenDigZoneConfig      = 0
	GenDigZoneOTP         = 1
	GenDigZoneData        = 2
	GenDigZoneSharedNonce = 3
	GenDigZoneCounter     = 4
	GenDigZoneKeyConfig   = 5

	// Nonce modes.
	NonceModeSeedUpdate   = 0x00
	NonceModeNoSeedUpdate = 0x01
	NonceModePassthrough  = 0x03
	nonceModeMask         = 0x03
	nonceModeInputLen64   = 0x20
	nonceModeTargetMask   = 0xC0
	nonceModeTargetTemp   = 0x00

	// NumInSize is the size of the NumIn value for random nonces.
	NumInSize = 20

	// SerialSize is the size of the device serial number.
	SerialSize = 9
)

// Error is an error returned by this package.
type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrBadParam       Error = "cryptoauth/host: bad parameter"
	ErrTempKeyInvalid Error = "cryptoauth/host: TempKey is not valid for this operation"
)

// TempKey mirrors the device's TempKey register and its flags.
type TempKey struct {
	Value      [64]byte
	KeyID      uint8
	SourceFlag uint8 // 0: random, 1: not random (pass-through).
	GenDigData bool
	GenKeyData bool
	NoMacFlag  bool
	Valid      bool
	Is64       bool
}

// Nonce computes the TempKey produced by a Nonce command (atcah_nonce).
//
// For the random modes randOut is the 32-byte value the device returned and
// numIn the 20-byte host input; for pass-through mode numIn holds the 32 (or 64)
// byte value loaded into TempKey and randOut is ignored. zero is the command's
// Param2.
func Nonce[H hash.SHA256](h H, tk *TempKey, mode uint8, zero uint16, numIn []byte, randOut []byte) error {
	calc := mode & nonceModeMask
	switch calc {
	case NonceModeSeedUpdate, NonceModeNoSeedUpdate:
		if len(randOut) != 32 || len(numIn) != NumInSize {
			return ErrBadParam
		}
		if zero&0x8000 != 0 {
			// TempKey calculation mode: the device returned TempKey itself.
			copy(tk.Value[:32], randOut)
		} else {
			var msg [32 + NumInSize + 3]byte
			copy(msg[:], randOut)
			copy(msg[32:], numIn)
			msg[52] = opNonce
			msg[53] = mode
			msg[54] = 0x00
			d, err := h.Sum256(msg[:])
			if err != nil {
				return err
			}
			copy(tk.Value[:32], d[:])
			tk.SourceFlag = 0
			tk.KeyID = 0
			tk.GenDigData = false
			tk.NoMacFlag = false
			tk.Valid = true
		}
		tk.Is64 = false

	case NonceModePassthrough:
		if mode&nonceModeTargetMask != nonceModeTargetTemp {
			// Message digest or alternate key buffer: TempKey is unaffected
			// apart from being invalidated.
			tk.SourceFlag = 1
			tk.KeyID = 0
			tk.GenDigData = false
			tk.NoMacFlag = false
			tk.Valid = false
			return nil
		}
		n := 32
		if mode&nonceModeInputLen64 != 0 {
			n = 64
		}
		if len(numIn) != n {
			return ErrBadParam
		}
		copy(tk.Value[:], numIn)
		tk.Is64 = n == 64
		tk.SourceFlag = 1
		tk.KeyID = 0
		tk.GenDigData = false
		tk.NoMacFlag = false
		tk.Valid = true

	default:
		return ErrBadParam
	}
	return nil
}

// GenDigParams describes a GenDig command for GenDig.
type GenDigParams struct {
	Zone        uint8
	KeyID       uint16
	SlotConfig  uint16 // Key config zone only.
	KeyConfig   uint16 // Key config zone only.
	SlotLocked  uint8  // Key config zone only.
	Counter     uint32 // Counter zone only.
	IsKeyNoMac  bool   // Data zone: SlotConfig.NoMac of KeyID.
	StoredValue []byte // 32-byte value of the referenced key or block.
	OtherData   []byte // Required for shared nonce and NoMac keys.
	Serial      [SerialSize]byte
}

// GenDig updates tk as the device does for a GenDig command (atcah_gen_dig).
func GenDig[H hash.SHA256](h H, tk *TempKey, p *GenDigParams) error {
	if p.Zone > GenDigZoneKeyConfig {
		return ErrBadParam
	}
	if p.Zone <= GenDigZoneData && len(p.StoredValue) != 32 {
		return ErrBadParam
	}
	if (p.Zone == GenDigZoneSharedNonce || (p.Zone == GenDigZoneData && p.IsKeyNoMac)) && len(p.OtherData) < 4 {
		return ErrBadParam
	}

	var msg [96]byte
	i := 0

	// (1) 32-byte input key.
	switch p.Zone {
	case GenDigZoneSharedNonce:
		if p.KeyID&0x8000 != 0 {
			copy(msg[i:], tk.Value[:32])
		} else {
			if len(p.OtherData) < 32 {
				return ErrBadParam
			}
			copy(msg[i:], p.OtherData[:32])
		}
	case GenDigZoneCounter, GenDigZoneKeyConfig:
		// 32 zero bytes.
	default:
		copy(msg[i:], p.StoredValue)
	}
	i += 32

	// (2)-(4) Opcode, Param1, Param2 (or OtherData for NoMac keys).
	if p.Zone == GenDigZoneData && p.IsKeyNoMac {
		copy(msg[i:], p.OtherData[:4])
		i += 4
	} else {
		msg[i] = opGenDig
		msg[i+1] = p.Zone
		msg[i+2] = byte(p.KeyID)
		if p.Zone == GenDigZoneSharedNonce {
			msg[i+3] = 0
		} else {
			msg[i+3] = byte(p.KeyID >> 8)
		}
		i += 4
	}

	// (5)-(6) SN[8], SN[0:2].
	msg[i] = p.Serial[8]
	msg[i+1] = p.Serial[0]
	msg[i+2] = p.Serial[1]
	i += 3

	// (7)
	switch p.Zone {
	case GenDigZoneCounter:
		msg[i] = 0
		msg[i+1] = byte(p.Counter)
		msg[i+2] = byte(p.Counter >> 8)
		msg[i+3] = byte(p.Counter >> 16)
		msg[i+4] = byte(p.Counter >> 24)
		i += 5 + 20
	case GenDigZoneKeyConfig:
		msg[i] = 0
		msg[i+1] = byte(p.SlotConfig)
		msg[i+2] = byte(p.SlotConfig >> 8)
		msg[i+3] = byte(p.KeyConfig)
		msg[i+4] = byte(p.KeyConfig >> 8)
		msg[i+5] = p.SlotLocked
		i += 6 + 19
	default:
		i += 25
	}

	// (8) 32 bytes TempKey or OtherData.
	if p.Zone == GenDigZoneSharedNonce && p.KeyID&0x8000 != 0 {
		if len(p.OtherData) < 32 {
			return ErrBadParam
		}
		copy(msg[i:], p.OtherData[:32])
	} else {
		copy(msg[i:], tk.Value[:32])
	}
	i += 32

	d, err := h.Sum256(msg[:i])
	if err != nil {
		return err
	}
	copy(tk.Value[:32], d[:])
	tk.Valid = true
	if p.Zone == GenDigZoneData && p.KeyID <= 15 {
		tk.GenDigData = true
		tk.KeyID = uint8(p.KeyID & 0x0F)
		tk.NoMacFlag = p.IsKeyNoMac
	} else {
		tk.GenDigData = false
		tk.KeyID = 0
	}
	return nil
}

// WriteMAC encrypts a 32-byte block for an encrypted Write command and returns
// the ciphertext and the authorizing MAC (atcah_write_auth_mac). zone and
// address are the Write command's Param1 and Param2.
func WriteMAC[H hash.SHA256](h H, tk *TempKey, zone uint8, address uint16, serial [SerialSize]byte, plain [32]byte) (cipher, mac [32]byte, err error) {
	if tk.NoMacFlag || !tk.Valid {
		tk.Valid = false
		return cipher, mac, ErrTempKeyInvalid
	}

	for i := range cipher {
		cipher[i] = plain[i] ^ tk.Value[i]
	}

	var msg [96]byte
	copy(msg[0:32], tk.Value[:32])
	msg[32] = opWrite
	msg[33] = zone
	msg[34] = byte(address)
	msg[35] = byte(address >> 8)
	msg[36] = serial[8]
	msg[37] = serial[0]
	msg[38] = serial[1]
	// 25 zeros at 39..63.
	copy(msg[64:96], plain[:])
	mac, err = h.Sum256(msg[:])
	return cipher, mac, err
}

// PrivWriteMAC encrypts a 36-byte private key value (4 zero pad bytes
// followed by the 32-byte key) for an encrypted PrivWrite command and returns
// the ciphertext and authorizing MAC (atcah_privwrite_auth_mac).
func PrivWriteMAC[H hash.SHA256](h H, tk *TempKey, zone uint8, keyID uint16, serial [SerialSize]byte, plain [36]byte) (cipher [36]byte, mac [32]byte, err error) {
	if tk.NoMacFlag || !tk.Valid {
		tk.Valid = false
		return cipher, mac, ErrTempKeyInvalid
	}

	for i := 0; i < 32; i++ {
		cipher[i] = plain[i] ^ tk.Value[i]
	}
	session2, err := h.Sum256(tk.Value[:32])
	if err != nil {
		return cipher, mac, err
	}
	for i := 32; i < 36; i++ {
		cipher[i] = plain[i] ^ session2[i-32]
	}

	var msg [96]byte
	copy(msg[0:32], tk.Value[:32])
	msg[32] = opPrivWrite
	msg[33] = zone
	msg[34] = byte(keyID)
	msg[35] = byte(keyID >> 8)
	msg[36] = serial[8]
	msg[37] = serial[0]
	msg[38] = serial[1]
	// 21 zeros at 39..59.
	copy(msg[60:96], plain[:])
	mac, err = h.Sum256(msg[:])
	return cipher, mac, err
}

// IODecrypt decrypts data returned under IO protection (ECDH or KDF with
// encrypted output) in place (atcah_io_decrypt). outNonce is the output nonce
// returned with the data; data must be a multiple of 32 bytes and outNonce must
// hold 16 bytes per 32-byte block.
func IODecrypt[H hash.SHA256](h H, ioKey [32]byte, outNonce []byte, data []byte) error {
	if len(data)%32 != 0 || len(outNonce) < 16*(len(data)/32) {
		return ErrBadParam
	}
	for block := 0; block < len(data)/32; block++ {
		key, err := h.Sum256(ioKey[:], outNonce[16*block:16*block+16])
		if err != nil {
			return err
		}
		for i := 0; i < 32; i++ {
			data[32*block+i] ^= key[i]
		}
	}
	return nil
}
