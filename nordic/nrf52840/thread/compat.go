// Package thread binds the portable Thread 1.3 stack
// (pkg.si-go.dev/drivers/protocol/thread) to the nRF52840 IEEE 802.15.4 radio
// and the NRF_ECB AES engine.
//
// The aliases and forwarders below keep existing imports of this package
// compiling; new code should import protocol/thread directly.
package thread

import pthread "pkg.si-go.dev/drivers/protocol/thread"

// Deprecated: use the types in pkg.si-go.dev/drivers/protocol/thread.
type (
	UDPDatagram   = pthread.UDPDatagram
	Reassembler   = pthread.Reassembler
	TLV           = pthread.TLV
	LeaderData    = pthread.LeaderData
	MLEMessage    = pthread.MLEMessage
	NetworkConfig = pthread.NetworkConfig
)

// Deprecated: use the constants in pkg.si-go.dev/drivers/protocol/thread.
const (
	MLEUDPPort                 = pthread.MLEUDPPort
	ThreadManagementPort       = pthread.ThreadManagementPort
	IPv6NextHeaderUDP          = pthread.IPv6NextHeaderUDP
	MaxIPv6DatagramSize        = pthread.MaxIPv6DatagramSize
	MaxSingleFrame6Lo          = pthread.MaxSingleFrame6Lo
	MLECmdLinkRequest          = pthread.MLECmdLinkRequest
	MLECmdLinkAccept           = pthread.MLECmdLinkAccept
	MLECmdLinkAcceptAndRequest = pthread.MLECmdLinkAcceptAndRequest
	MLECmdAdvertisement        = pthread.MLECmdAdvertisement
	MLECmdParentRequest        = pthread.MLECmdParentRequest
	MLECmdParentResponse       = pthread.MLECmdParentResponse
	MLECmdChildIDRequest       = pthread.MLECmdChildIDRequest
	MLECmdChildIDResponse      = pthread.MLECmdChildIDResponse
	TLVSourceAddress           = pthread.TLVSourceAddress
	TLVMode                    = pthread.TLVMode
	TLVTimeout                 = pthread.TLVTimeout
	TLVChallenge               = pthread.TLVChallenge
	TLVResponse                = pthread.TLVResponse
	TLVLinkLayerFrameCounter   = pthread.TLVLinkLayerFrameCounter
	TLVMLEFrameCounter         = pthread.TLVMLEFrameCounter
	TLVRoute64                 = pthread.TLVRoute64
	TLVLeaderData              = pthread.TLVLeaderData
	TLVScanMask                = pthread.TLVScanMask
	TLVVersion                 = pthread.TLVVersion
	ThreadProtocolVersion      = pthread.ThreadProtocolVersion
	MLESecSuite154             = pthread.MLESecSuite154
	MLESecSuiteNone            = pthread.MLESecSuiteNone
)

// Deprecated: use the errors in pkg.si-go.dev/drivers/protocol/thread. These are the same values.
var (
	ErrPacketTooLarge  = pthread.ErrPacketTooLarge
	ErrMalformedPacket = pthread.ErrMalformedPacket
	ErrBadUDPChecksum  = pthread.ErrBadUDPChecksum
	ErrAuthFailed      = pthread.ErrAuthFailed
	ErrIncompleteFrag  = pthread.ErrIncompleteFrag
)

// Deprecated: use the variables in pkg.si-go.dev/drivers/protocol/thread. These are copies:
// assigning to them does not change the portable package.
var (
	LinkLocalAllNodes   = pthread.LinkLocalAllNodes
	LinkLocalAllRouters = pthread.LinkLocalAllRouters
)

// Deprecated: use pthread.EUI64ToIID.
func EUI64ToIID(extAddr [8]byte) [8]byte {
	return pthread.EUI64ToIID(extAddr)
}

// Deprecated: use pthread.IIDToEUI64.
func IIDToEUI64(iid [8]byte) [8]byte {
	return pthread.IIDToEUI64(iid)
}

// Deprecated: use pthread.LinkLocalAddr.
func LinkLocalAddr(extAddr [8]byte) [16]byte {
	return pthread.LinkLocalAddr(extAddr)
}

// Deprecated: use pthread.MeshLocalRLOCAddr.
func MeshLocalRLOCAddr(meshLocalPrefix [8]byte, rloc16 uint16) [16]byte {
	return pthread.MeshLocalRLOCAddr(meshLocalPrefix, rloc16)
}

// Deprecated: use pthread.MakeRLOC16.
func MakeRLOC16(routerID uint8, childID uint16) uint16 {
	return pthread.MakeRLOC16(routerID, childID)
}

// Deprecated: use pthread.UDPChecksum.
func UDPChecksum(srcIP, dstIP [16]byte, srcPort, dstPort uint16, payload []byte) uint16 {
	return pthread.UDPChecksum(srcIP, dstIP, srcPort, dstPort, payload)
}

// Deprecated: use pthread.Compress6LoWPANUDP.
func Compress6LoWPANUDP(d *UDPDatagram, meshLocalPrefix [8]byte, linkSrcExt *[8]byte, linkSrcShort *uint16, linkDstExt *[8]byte, linkDstShort *uint16, dst []byte) (int, error) {
	return pthread.Compress6LoWPANUDP(d, meshLocalPrefix, linkSrcExt, linkSrcShort, linkDstExt, linkDstShort, dst)
}

// Deprecated: use pthread.Decompress6LoWPANUDP.
func Decompress6LoWPANUDP(raw []byte, meshLocalPrefix [8]byte, linkSrcExt *[8]byte, linkSrcShort *uint16, linkDstExt *[8]byte, linkDstShort *uint16) (UDPDatagram, error) {
	return pthread.Decompress6LoWPANUDP(raw, meshLocalPrefix, linkSrcExt, linkSrcShort, linkDstExt, linkDstShort)
}

// Deprecated: use pthread.Fragment6LoWPAN.
func Fragment6LoWPAN(compressed []byte, tag uint16, maxFramePayload int) ([][]byte, error) {
	return pthread.Fragment6LoWPAN(compressed, tag, maxFramePayload)
}

// Deprecated: use pthread.DeriveThreadKeys.
func DeriveThreadKeys(masterKey [16]byte, keySequence uint32) (mleKey [16]byte, macKey [16]byte) {
	return pthread.DeriveThreadKeys(masterKey, keySequence)
}

// Deprecated: use pthread.EncodeLeaderDataTLV.
func EncodeLeaderDataTLV(ld LeaderData) TLV {
	return pthread.EncodeLeaderDataTLV(ld)
}

// Deprecated: use pthread.EncodeTLVs.
func EncodeTLVs(tlvs []TLV, dst []byte) (int, error) {
	return pthread.EncodeTLVs(tlvs, dst)
}

// Deprecated: use pthread.DecodeTLVs.
func DecodeTLVs(src []byte) ([]TLV, error) {
	return pthread.DecodeTLVs(src)
}

// Deprecated: use pthread.DefaultNetworkConfig.
func DefaultNetworkConfig() NetworkConfig {
	return pthread.DefaultNetworkConfig()
}
