package cryptoauth

// Zone selects a memory zone for Read, Write and related commands.
type Zone uint8

const (
	ZoneConfig Zone = 0x00
	ZoneOTP    Zone = 0x01
	ZoneData   Zone = 0x02

	// ZoneReadWrite32 selects a 32-byte (block) access instead of 4 bytes.
	ZoneReadWrite32 Zone = 0x80
	// ZoneEncrypted marks a Write/PrivWrite whose data is encrypted.
	ZoneEncrypted Zone = 0x40

	zoneMask = 0x03
)

const (
	BlockSize = 32
	WordSize  = 4
)

// Address encodes the Param2 address of a zone access. offset is the 4-byte
// word within the block.
func Address(zone Zone, slot uint16, block, offset uint8) (uint16, error) {
	offset &= 0x07
	switch zone & zoneMask {
	case ZoneConfig, ZoneOTP:
		return uint16(block)<<3 | uint16(offset), nil
	case ZoneData:
		if slot > 15 {
			return 0, ErrBadParam
		}
		return slot<<3 | uint16(offset) | uint16(block)<<8, nil
	default:
		return 0, ErrBadParam
	}
}

// ZoneSize returns the size in bytes of a zone (or of a data slot) on device
// type t.
func ZoneSize(t DeviceType, zone Zone, slot uint16) (int, error) {
	switch t {
	case ATSHA204A:
		switch zone & zoneMask {
		case ZoneConfig:
			return 88, nil
		case ZoneOTP:
			return 64, nil
		case ZoneData:
			return 32, nil
		}
	case ATSHA206A:
		switch zone & zoneMask {
		case ZoneConfig:
			return 88, nil
		case ZoneOTP:
			return 0, nil
		case ZoneData:
			return 32, nil
		}
	case ATECC108A, ATECC508A, ATECC608:
		switch zone & zoneMask {
		case ZoneConfig:
			return 128, nil
		case ZoneOTP:
			return 64, nil
		case ZoneData:
			switch {
			case slot < 8:
				return 36, nil
			case slot == 8:
				return 416, nil
			case slot < 16:
				return 72, nil
			}
		}
	}
	return 0, ErrBadParam
}
