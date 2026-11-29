package cryptoauth

import "time"

// Opcode is a CryptoAuthentication command opcode.
type Opcode uint8

const (
	OpPause       Opcode = 0x01
	OpRead        Opcode = 0x02
	OpMAC         Opcode = 0x08
	OpHMAC        Opcode = 0x11
	OpWrite       Opcode = 0x12
	OpDelete      Opcode = 0x13
	OpGenDig      Opcode = 0x15
	OpNonce       Opcode = 0x16
	OpLock        Opcode = 0x17
	OpRandom      Opcode = 0x1B
	OpDeriveKey   Opcode = 0x1C
	OpUpdateExtra Opcode = 0x20
	OpCounter     Opcode = 0x24
	OpCheckMac    Opcode = 0x28
	OpInfo        Opcode = 0x30
	OpGenKey      Opcode = 0x40
	OpSign        Opcode = 0x41
	OpECDH        Opcode = 0x43
	OpVerify      Opcode = 0x45
	OpPrivWrite   Opcode = 0x46
	OpSHA         Opcode = 0x47
	OpAES         Opcode = 0x51
	OpKDF         Opcode = 0x56
	OpSelfTest    Opcode = 0x77
	OpSecureBoot  Opcode = 0x80
)

// DeviceType identifies a CryptoAuthentication part.
type DeviceType uint8

const (
	ATSHA204A DeviceType = iota
	ATECC108A
	ATECC508A
	ATECC608 // ATECC608A, ATECC608B and ATECC608C.
	ATSHA206A
	ECC204
	TA010
	SHA104
	SHA105
)

func (t DeviceType) String() string {
	switch t {
	case ATSHA204A:
		return "ATSHA204A"
	case ATECC108A:
		return "ATECC108A"
	case ATECC508A:
		return "ATECC508A"
	case ATECC608:
		return "ATECC608"
	case ATSHA206A:
		return "ATSHA206A"
	case ECC204:
		return "ECC204"
	case TA010:
		return "TA010"
	case SHA104:
		return "SHA104"
	case SHA105:
		return "SHA105"
	default:
		return "unknown"
	}
}

// IsCA2 reports whether t belongs to the second-generation family, which does
// not use a word-address write before reads and is not idled after commands.
func (t DeviceType) IsCA2() bool {
	switch t {
	case ECC204, TA010, SHA104, SHA105:
		return true
	}
	return false
}

// Clock divider values of the ATECC608 ChipMode byte (bits 7..3).
const (
	ClockDividerM0 uint8 = 0x00
	ClockDividerM1 uint8 = 0x28
	ClockDividerM2 uint8 = 0x68

	ClockDividerMask uint8 = 0xF8
)

type execTime struct {
	op Opcode
	ms uint16
}

// ExecutionTime returns the maximum execution time of op on device type t.
// clockDivider is the ATECC608 ChipMode clock divider (ignored for other
// devices). ok is false when the device does not implement op.
func ExecutionTime(t DeviceType, clockDivider uint8, op Opcode) (d time.Duration, ok bool) {
	var table []execTime
	switch t {
	case ATSHA204A:
		table = execTimesSHA204[:]
	case ATSHA206A:
		table = execTimesSHA206[:]
	case ATECC108A:
		table = execTimesECC108[:]
	case ATECC508A:
		table = execTimesECC508[:]
	case ATECC608:
		switch clockDivider & ClockDividerMask {
		case ClockDividerM1:
			table = execTimesECC608M1[:]
		case ClockDividerM2:
			table = execTimesECC608M2[:]
		default:
			table = execTimesECC608M0[:]
		}
	case ECC204, TA010:
		table = execTimesECC204[:]
	case SHA104, SHA105:
		table = execTimesSHA10x[:]
	}
	for _, e := range table {
		if e.op == op {
			return time.Duration(e.ms) * time.Millisecond, true
		}
	}
	return 0, false
}
