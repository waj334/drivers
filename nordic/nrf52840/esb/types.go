// Package esb implements Nordic Enhanced ShockBurst (ESB) and custom 2.4 GHz
// proprietary GFSK protocols (1 Mbps / 2 Mbps, 8 address pipes, 1..252-byte
// dynamic payloads, 2-bit PID duplicate detection, PTX auto-retransmit, and
// PRX auto-ACK with optional piggybacked ACK payloads) on the nRF52840 (NRF_RADIO).
package esb

import (
	"errors"
	"time"
)

const (
	MaxPipes           = 8
	MaxLegacyPayload   = 32  // nRF24L01+ wire-compatible 6-bit LENGTH limit
	MaxExtendedPayload = 252 // nRF52 8-bit LENGTH extended ESB limit
)

// Role selects Primary Transmitter (PTX) or Primary Receiver (PRX) operation.
type Role uint8

const (
	RolePTX Role = iota
	RolePRX
)

// Bitrate selects the on-air GFSK modulation symbol rate.
type Bitrate uint8

const (
	Bitrate1Mbps Bitrate = 0
	Bitrate2Mbps Bitrate = 1
)

// CRCMMode configures hardware CRC length.
type CRCMode uint8

const (
	CRCOff   CRCMode = 0
	CRC8Bit  CRCMode = 1
	CRC16Bit CRCMode = 2
	CRC24Bit CRCMode = 3
)

var (
	ErrInvalidPipe    = errors.New("esb: invalid pipe index (must be 0..7)")
	ErrInvalidPayload = errors.New("esb: payload length out of range")
	ErrInvalidConfig  = errors.New("esb: invalid radio or address configuration")
	ErrRadioBusy      = errors.New("esb: radio owned by another protocol")
	ErrNoAck          = errors.New("esb: maximum retransmissions reached without ACK")
	ErrTimeout        = errors.New("esb: receive timeout")
)

// PipeAddresses defines the 8 logical ESB pipe addresses:
//   - Pipe 0: BaseAddr0[0..AddrLen-2] + Prefixes[0]
//   - Pipes 1..7: BaseAddr1[0..AddrLen-2] + Prefixes[1..7]
type PipeAddresses struct {
	AddrLen     uint8   // Total address width in bytes (3..5, default 5)
	BaseAddr0   [4]byte // Base bytes for pipe 0
	BaseAddr1   [4]byte // Base bytes shared by pipes 1..7
	Prefixes    [MaxPipes]byte
	RxPipesMask uint8 // Bitmask of enabled RX pipes (bits 0..7)
}

// DefaultPipeAddresses returns Nordic's standard default 5-byte ESB pipe addresses
// (Pipe 0 = E7:E7:E7:E7:E7, Pipes 1..7 = C2:C2:C2:C2:{C2..C8}).
func DefaultPipeAddresses() PipeAddresses {
	return PipeAddresses{
		AddrLen:     5,
		BaseAddr0:   [4]byte{0xE7, 0xE7, 0xE7, 0xE7},
		BaseAddr1:   [4]byte{0xC2, 0xC2, 0xC2, 0xC2},
		Prefixes:    [MaxPipes]byte{0xE7, 0xC2, 0xC3, 0xC4, 0xC5, 0xC6, 0xC7, 0xC8},
		RxPipesMask: 0xFF,
	}
}

// Config configures the Enhanced ShockBurst transceiver.
type Config struct {
	Role              Role
	Bitrate           Bitrate
	RFChannel         uint8 // 0..100 -> 2400..2500 MHz (default 2 = 2402 MHz)
	TxPowerdBm        int8  // -40..+8 dBm
	CRC               CRCMode
	MaxPayloadLen     uint8 // 1..32 (nRF24L01+ 6-bit DPL) or 33..252 (nRF52 8-bit DPL)
	SelectiveAutoAck  bool  // Honor per-packet noAck flag in S1 PCF
	RetransmitCount   uint8 // PTX retries on missing ACK (default 3)
	RetransmitDelay   time.Duration
	AckWaitTimeout    time.Duration
	Addresses         PipeAddresses
}

// DefaultConfig returns a ready-to-use 2 Mbps nRF24L01+/nRF52-compatible ESB configuration.
func DefaultConfig(role Role) Config {
	return Config{
		Role:             role,
		Bitrate:          Bitrate2Mbps,
		RFChannel:        2,
		TxPowerdBm:       4,
		CRC:              CRC16Bit,
		MaxPayloadLen:    MaxLegacyPayload,
		SelectiveAutoAck: true,
		RetransmitCount:  3,
		RetransmitDelay:  600 * time.Microsecond,
		AckWaitTimeout:   500 * time.Microsecond,
		Addresses:        DefaultPipeAddresses(),
	}
}

// Packet represents a received ESB frame (or received ACK payload).
type Packet struct {
	Pipe    uint8
	PID     uint8
	NoAck   bool
	RSSI    int8
	Payload []byte
}

// RawProprietaryConfig configures NRF_RADIO for custom 2.4 GHz proprietary GFSK protocols
// outside standard ESB framing (covering the full 2360..2500 MHz band).
type RawProprietaryConfig struct {
	FrequencyMHz  uint16 // 2360..2500 MHz
	Bitrate       Bitrate
	TxPowerdBm    int8
	Base0         uint32
	Prefix0       uint8
	BaseLenBytes  uint8 // 2..4 (total on-air address = BaseLenBytes + 1)
	StaticLen     uint8 // 0 for dynamic 1-byte length prefix, >0 for fixed-length frames
	MaxPayloadLen uint8 // 1..254
	BigEndian     bool
	Whitening     bool
	WhiteIV       uint8
	CRC           CRCMode
	CRCPoly       uint32
	CRCInit       uint32
}

// PackS1 encodes a 2-bit Packet ID (0..3) and NO_ACK bit into the 3-bit ESB S1 field.
// Per Nordic ESB wire format, S1 bit[2:1] = PID and bit[0] = NO_ACK (inverted ACK bit when !SelectiveAutoAck).
func PackS1(pid uint8, noAck bool, selectiveAutoAck bool) uint8 {
	ackBit := uint8(0)
	if selectiveAutoAck && noAck {
		ackBit = 1
	}
	return ((pid & 0x03) << 1) | ackBit
}

// UnpackS1 extracts the 2-bit PID and NO_ACK flag from an ESB S1 byte.
func UnpackS1(s1 uint8, selectiveAutoAck bool) (pid uint8, noAck bool) {
	pid = (s1 >> 1) & 0x03
	if selectiveAutoAck {
		noAck = (s1 & 0x01) != 0
	}
	return pid, noAck
}

// ReverseBits8 reverses the bit order of b (used when converting nRF24L01+ MSB-first
// address bytes to NRF_RADIO LSB-first BASE/PREFIX registers).
func ReverseBits8(b byte) byte {
	b = (b&0xF0)>>4 | (b&0x0F)<<4
	b = (b&0xCC)>>2 | (b&0x33)<<2
	b = (b&0xAA)>>1 | (b&0x55)<<1
	return b
}

// EncodeBaseAndPrefix packs an ESB base address slice (2..4 bytes) into the 32-bit
// NRF_RADIO BASE register format (bit-reversed per byte for nRF24L01+ air compatibility).
func EncodeBaseAddress(base [4]byte, baseLen uint8) uint32 {
	switch baseLen {
	case 2:
		return uint32(ReverseBits8(base[0]))<<24 | uint32(ReverseBits8(base[1]))<<16
	case 3:
		return uint32(ReverseBits8(base[0]))<<24 | uint32(ReverseBits8(base[1]))<<16 | uint32(ReverseBits8(base[2]))<<8
	default:
		return uint32(ReverseBits8(base[0]))<<24 | uint32(ReverseBits8(base[1]))<<16 |
			uint32(ReverseBits8(base[2]))<<8 | uint32(ReverseBits8(base[3]))
	}
}
