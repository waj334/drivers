package cryptoauth

import "pkg.si-go.dev/chip/core/hal/crc"

// CRCParams is the CryptoAuthentication CRC-16 algorithm. A CRC
// implementation passed to NewDevice must compute exactly this algorithm.
var CRCParams = crc.CRC16CryptoAuth

// SoftwareCRC returns the portable software CRC-16 implementation.
func SoftwareCRC() crc.Software { return crc.NewSoftware(CRCParams) }

// CRC16 computes the CryptoAuthentication CRC-16 in software and returns it in
// little-endian byte order as transmitted.
func CRC16(data []byte) [2]byte {
	return crcBytes(SoftwareCRC().Checksum(data))
}

// CRC16Value is CRC16 as a uint16 (as used by the Lock command summary).
func CRC16Value(data []byte) uint16 {
	return uint16(SoftwareCRC().Checksum(data))
}

func crcBytes(v uint32) [2]byte { return [2]byte{byte(v), byte(v >> 8)} }

// checkCRCImpl verifies that c computes the CryptoAuth CRC-16 using two
// known answers: the wake token (04 11 -> 0x4333) and the standard check
// string "123456789" (-> 0xBCDD).
func checkCRCImpl[C crc.CRC](c C) error {
	if c.Checksum(wakeTokenOK[:2]) != uint32(wakeTokenOK[2])|uint32(wakeTokenOK[3])<<8 {
		return ErrBadCRC
	}
	if c.Checksum([]byte("123456789")) != 0xBCDD {
		return ErrBadCRC
	}
	return nil
}
