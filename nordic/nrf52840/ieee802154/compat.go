// Package ieee802154 drives the nRF52840 IEEE 802.15.4 250 kbps O-QPSK radio
// (channels 11..26, unslotted CSMA-CA, CCA, energy detection scan,
// PAN/short/extended address filtering and automatic 192 us Immediate-ACK
// turnaround). Device implements pkg.si-go.dev/drivers/protocol/ieee802154.Link.
//
// The frame types, codec and CCM* security live in
// pkg.si-go.dev/drivers/protocol/ieee802154. The aliases and forwarders below
// keep existing imports of this package compiling.
package ieee802154

import (
	pieee "pkg.si-go.dev/drivers/protocol/ieee802154"
)

// Deprecated: use the protocol/ieee802154 types.
type (
	FrameType         = pieee.FrameType
	AddrMode          = pieee.AddrMode
	SecurityLevel     = pieee.SecurityLevel
	KeyIDMode         = pieee.KeyIDMode
	AuxSecurityHeader = pieee.AuxSecurityHeader
	Frame             = pieee.Frame
)

// Link is the original eight-method link contract: protocol/ieee802154.Link
// plus channel control.
//
// Deprecated: upper-layer stacks use protocol/ieee802154.Link.
type Link interface {
	pieee.Link
	Channel() uint8
	SetChannel(ch uint8) error
}

// Deprecated: use the protocol/ieee802154 constants.
const (
	MinChannel      = pieee.MinChannel
	MaxChannel      = pieee.MaxChannel
	AllChannelsMask = pieee.AllChannelsMask

	MaxPSDUSize    = pieee.MaxPSDUSize
	FCSSize        = pieee.FCSSize
	MaxMACFrameLen = pieee.MaxMACFrameLen

	BroadcastPANID     = pieee.BroadcastPANID
	BroadcastShortAddr = pieee.BroadcastShortAddr
	UnassignedShort    = pieee.UnassignedShort

	FrameBeacon     = pieee.FrameBeacon
	FrameData       = pieee.FrameData
	FrameAck        = pieee.FrameAck
	FrameMACCommand = pieee.FrameMACCommand

	AddrNone     = pieee.AddrNone
	AddrShort    = pieee.AddrShort
	AddrExtended = pieee.AddrExtended

	SecNone      = pieee.SecNone
	SecMIC32     = pieee.SecMIC32
	SecMIC64     = pieee.SecMIC64
	SecMIC128    = pieee.SecMIC128
	SecEnc       = pieee.SecEnc
	SecEncMIC32  = pieee.SecEncMIC32
	SecEncMIC64  = pieee.SecEncMIC64
	SecEncMIC128 = pieee.SecEncMIC128

	KeyIDImplicit = pieee.KeyIDImplicit
	KeyIDIndex    = pieee.KeyIDIndex
	KeyIDSource4  = pieee.KeyIDSource4
	KeyIDSource8  = pieee.KeyIDSource8

	CmdAssociationRequest  = pieee.CmdAssociationRequest
	CmdAssociationResponse = pieee.CmdAssociationResponse
	CmdDataRequest         = pieee.CmdDataRequest
	CmdBeaconRequest       = pieee.CmdBeaconRequest
)

// Deprecated: use the protocol/ieee802154 errors. These are the same values.
var (
	ErrInvalidChannel = pieee.ErrInvalidChannel
	ErrFrameTooLarge  = pieee.ErrFrameTooLarge
	ErrMalformedFrame = pieee.ErrMalformedFrame
	ErrSecurityFailed = pieee.ErrSecurityFailed
	ErrChannelBusy    = pieee.ErrChannelBusy
	ErrNoAck          = pieee.ErrNoAck
	ErrTimeout        = pieee.ErrTimeout
	ErrRadioBusy      = pieee.ErrRadioBusy
)

// Deprecated: use protocol/ieee802154.ChannelFrequencyMHz.
func ChannelFrequencyMHz(ch uint8) (uint16, error) { return pieee.ChannelFrequencyMHz(ch) }

// Deprecated: use protocol/ieee802154.BuildCCMNonce.
func BuildCCMNonce(srcExt [8]byte, frameCounter uint32, level SecurityLevel) [13]byte {
	return pieee.BuildCCMNonce(srcExt, frameCounter, level)
}

// Deprecated: use protocol/ieee802154.EncodeImmAck.
func EncodeImmAck(seq uint8, framePending bool, dst []byte) (int, error) {
	return pieee.EncodeImmAck(seq, framePending, dst)
}

// Deprecated: use protocol/ieee802154.EncodeHeader.
func EncodeHeader(f *Frame, dst []byte) (int, error) { return pieee.EncodeHeader(f, dst) }

// Deprecated: use protocol/ieee802154.EncodeFrame.
func EncodeFrame(f *Frame, dst []byte) (int, error) { return pieee.EncodeFrame(f, dst) }

// Deprecated: use protocol/ieee802154.DecodeFrame.
func DecodeFrame(src []byte, out *Frame) (hdrLen int, err error) { return pieee.DecodeFrame(src, out) }
