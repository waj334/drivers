// Package ant implements a pure-Go 2.4 GHz ANT wireless protocol driver (1 Mbps
// GFSK, 8 logical channels, Master/Slave channel periods, wildcard Channel ID
// pairing, Broadcast, Acknowledged, and multi-packet Burst transfers) for the
// Nordic Semiconductor nRF52840 transceiver (NRF_RADIO).
package ant

import (
	"encoding/binary"
	"errors"
	"time"
)

const (
	MaxChannels      = 8
	MaxNetworks      = 4
	MaxRFChannel     = 100 // 2400 + offset MHz (2400..2500 MHz)
	DefaultRFChannel = 66  // 2466 MHz (standard ANT default)
	ANTPlusRFChannel = 57  // 2457 MHz (ANT+ sport/sensor RF channel)
	DefaultPeriod    = 8192 // 8192 / 32768 s = 250 ms (4.00 Hz)
	PayloadSize      = 8
	WireFrameSize    = 15 // Length(1) + ChannelID(4) + MsgType(1) + Seq(1) + Payload(8)
)

// ANT Data message identifiers.
const (
	DataBroadcast    uint8 = 0x4E
	DataAcknowledged uint8 = 0x4F
	DataBurst        uint8 = 0x50
	dataAckResponse  uint8 = 0x80
)

// Burst sequence flag bits (upper 3 bits of sequence byte, per ANT protocol).
const (
	BurstSeqFirst uint8 = 0x00
	BurstSeq1     uint8 = 0x20
	BurstSeq2     uint8 = 0x40
	BurstSeq3     uint8 = 0x60
	BurstSeqLast  uint8 = 0x80
	BurstSeqMask  uint8 = 0xE0
)

// ChannelType defines the role and directionality of an ANT logical channel.
type ChannelType uint8

const (
	ChannelSlave        ChannelType = 0x00 // Bidirectional Slave (RX primary, TX ACK/reverse)
	ChannelMaster       ChannelType = 0x10 // Bidirectional Master (TX primary, RX ACK/reverse)
	ChannelSlaveRxOnly  ChannelType = 0x40 // Receive-only Slave
	ChannelMasterTxOnly ChannelType = 0x50 // Transmit-only Master (Broadcast only)
)

// DefaultPublicNetworkKey is the standard 64-bit ANT Public Network Key.
var DefaultPublicNetworkKey = [8]byte{0xE8, 0xE4, 0x21, 0x3B, 0x55, 0x7A, 0x67, 0xC1}

var (
	ErrInvalidChannel  = errors.New("ant: invalid channel index")
	ErrInvalidConfig   = errors.New("ant: invalid configuration parameter")
	ErrChannelClosed   = errors.New("ant: channel is not open")
	ErrRadioBusy       = errors.New("ant: radio owned by another protocol")
	ErrTimeout         = errors.New("ant: receive or ACK timeout")
	ErrTransferFailed  = errors.New("ant: acknowledged or burst transfer failed")
	ErrMalformedPacket = errors.New("ant: malformed over-the-air frame")
)

// ChannelID uniquely identifies an ANT Master transmitter on a given network and RF frequency.
// Setting DeviceNumber, DeviceType, or TransmissionType to 0 on a Slave acts as a wildcard.
type ChannelID struct {
	DeviceNumber     uint16
	DeviceType       uint8 // Bit 7 = Pairing bit, Bits 6..0 = Device Type ID
	TransmissionType uint8 // Bits 7..4 = Upper 4 bits of 20-bit Device Number
}

// ExtendedDeviceNumber returns the 20-bit ANT Extended Device Number formed by
// combining DeviceNumber (bits 15..0) with bits 7..4 of TransmissionType.
func (id ChannelID) ExtendedDeviceNumber() uint32 {
	return uint32(id.DeviceNumber) | (uint32(id.TransmissionType>>4) << 16)
}

// PairingBit reports whether bit 7 of DeviceType is set.
func (id ChannelID) PairingBit() bool {
	return (id.DeviceType & 0x80) != 0
}

// Matches reports whether a Slave filter id matches an incoming Master rxID
// according to ANT wildcard rules (0 in any Slave field matches any Master value).
func (id ChannelID) Matches(rxID ChannelID) bool {
	if id.DeviceNumber != 0 && id.DeviceNumber != rxID.DeviceNumber {
		return false
	}
	if (id.DeviceType&0x7F) != 0 && (id.DeviceType&0x7F) != (rxID.DeviceType&0x7F) {
		return false
	}
	if id.TransmissionType != 0 && id.TransmissionType != rxID.TransmissionType {
		return false
	}
	return true
}

// PeriodToDuration converts a 32.768 kHz ANT channel period tick count into a time.Duration.
func PeriodToDuration(ticks32kHz uint16) time.Duration {
	if ticks32kHz == 0 {
		return time.Second // 65536 / 32768 = 2s, fallback 1s
	}
	return (time.Duration(ticks32kHz) * time.Second) / 32768
}

// NextBurstSequence computes the ANT 3-bit burst sequence number (0x00 -> 0x20 -> 0x40 -> 0x60 -> 0x20...)
// for packet index pktIdx out of totalPkts, setting BurstSeqLast (0x80) on the final packet.
func NextBurstSequence(pktIdx, totalPkts int) uint8 {
	var seq uint8
	if pktIdx == 0 {
		seq = BurstSeqFirst
	} else {
		switch ((pktIdx - 1) % 3) + 1 {
		case 1:
			seq = BurstSeq1
		case 2:
			seq = BurstSeq2
		default:
			seq = BurstSeq3
		}
	}
	if pktIdx+1 >= totalPkts {
		seq |= BurstSeqLast
	}
	return seq
}

// DeriveSyncAddress derives the 32-bit NRF_RADIO BASE0 + 8-bit PREFIX0 sync word
// from an 8-byte ANT Network Key.
func DeriveSyncAddress(netKey [8]byte) (base0 uint32, prefix0 uint8) {
	// Fold 64-bit network key into 5-byte on-air sync address (avoiding 0x00/0xFF runs).
	b0 := (netKey[0] ^ netKey[4]) | 0x50
	b1 := netKey[1] ^ netKey[5] ^ 0xA5
	b2 := netKey[2] ^ netKey[6] ^ 0x5A
	b3 := netKey[3] ^ netKey[7] ^ 0x3C
	p0 := (netKey[0] + netKey[3] + netKey[7]) ^ 0x96
	if p0 == 0x00 || p0 == 0xFF || p0 == 0x55 || p0 == 0xAA {
		p0 ^= 0x35
	}
	base0 = uint32(b0)<<24 | uint32(b1)<<16 | uint32(b2)<<8 | uint32(b3)
	return base0, p0
}

// Message represents a received or transmitted ANT channel message.
type Message struct {
	Channel   uint8
	Type      uint8 // DataBroadcast (0x4E), DataAcknowledged (0x4F), or DataBurst (0x50)
	Sequence  uint8
	ChannelID ChannelID
	Payload   [PayloadSize]byte
	RSSI      int8
}

// EncodeWireFrame serializes an ANT over-the-air radio frame into dst (len >= WireFrameSize).
func EncodeWireFrame(id ChannelID, msgType uint8, seq uint8, payload [PayloadSize]byte, dst []byte) (int, error) {
	if len(dst) < WireFrameSize {
		return 0, ErrMalformedPacket
	}
	dst[0] = WireFrameSize - 1 // NRF_RADIO LENGTH byte (14 bytes follow)
	binary.LittleEndian.PutUint16(dst[1:3], id.DeviceNumber)
	dst[3] = id.DeviceType
	dst[4] = id.TransmissionType
	dst[5] = msgType
	dst[6] = seq
	copy(dst[7:15], payload[:])
	return WireFrameSize, nil
}

// DecodeWireFrame parses a 15-byte NRF_RADIO packet buffer into its ANT ChannelID,
// message type, sequence byte, and 8-byte payload.
func DecodeWireFrame(src []byte) (id ChannelID, msgType uint8, seq uint8, payload [PayloadSize]byte, err error) {
	if len(src) < WireFrameSize || src[0] != WireFrameSize-1 {
		return id, 0, 0, payload, ErrMalformedPacket
	}
	id = ChannelID{
		DeviceNumber:     binary.LittleEndian.Uint16(src[1:3]),
		DeviceType:       src[3],
		TransmissionType: src[4],
	}
	msgType = src[5]
	seq = src[6]
	copy(payload[:], src[7:15])
	return id, msgType, seq, payload, nil
}
