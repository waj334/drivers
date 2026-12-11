// Package mesh provides the nRF52840 BLE advertising bearer for the portable
// Bluetooth Mesh stack (pkg.si-go.dev/drivers/protocol/bluetooth/mesh) and
// runs that stack on the NRF_ECB AES engine.
//
// The aliases and forwarders below keep existing imports of this package
// compiling; new code should import protocol/bluetooth/mesh directly.
package mesh

import pmesh "pkg.si-go.dev/drivers/protocol/bluetooth/mesh"

// Deprecated: use the types in pkg.si-go.dev/drivers/protocol/bluetooth/mesh.
type (
	AddressType   = pmesh.AddressType
	NetworkKeys   = pmesh.NetworkKeys
	AppKeyEntry   = pmesh.AppKeyEntry
	NetworkPDU    = pmesh.NetworkPDU
	AccessMessage = pmesh.AccessMessage
	Bearer        = pmesh.Bearer
	NoopBearer    = pmesh.NoopBearer
)

// Deprecated: use the constants in pkg.si-go.dev/drivers/protocol/bluetooth/mesh.
const (
	ADTypePBAdv                    = pmesh.ADTypePBAdv
	ADTypeMeshMessage              = pmesh.ADTypeMeshMessage
	ADTypeMeshBeacon               = pmesh.ADTypeMeshBeacon
	BeaconTypeUnprovisioned        = pmesh.BeaconTypeUnprovisioned
	BeaconTypeSecureNetwork        = pmesh.BeaconTypeSecureNetwork
	MaxNetworkPDULen               = pmesh.MaxNetworkPDULen
	MaxUnsegAccessLen              = pmesh.MaxUnsegAccessLen
	MaxSegAccessLen                = pmesh.MaxSegAccessLen
	MaxSegmentsPerMsg              = pmesh.MaxSegmentsPerMsg
	SegAccessChunkLen              = pmesh.SegAccessChunkLen
	DefaultTTL                     = pmesh.DefaultTTL
	ReplayListCapacity             = pmesh.ReplayListCapacity
	MessageCacheCapacity           = pmesh.MessageCacheCapacity
	AddrUnassigned                 = pmesh.AddrUnassigned
	AddrAllProxies                 = pmesh.AddrAllProxies
	AddrAllFriends                 = pmesh.AddrAllFriends
	AddrAllRelays                  = pmesh.AddrAllRelays
	AddrAllNodes                   = pmesh.AddrAllNodes
	OpcodeConfigCompositionDataGet = pmesh.OpcodeConfigCompositionDataGet
	OpcodeConfigAppKeyAdd          = pmesh.OpcodeConfigAppKeyAdd
	OpcodeConfigModelAppBind       = pmesh.OpcodeConfigModelAppBind
	OpcodeGenericOnOffGet          = pmesh.OpcodeGenericOnOffGet
	OpcodeGenericOnOffSet          = pmesh.OpcodeGenericOnOffSet
	OpcodeGenericOnOffSetUnack     = pmesh.OpcodeGenericOnOffSetUnack
	OpcodeGenericOnOffStatus       = pmesh.OpcodeGenericOnOffStatus
	AddressUnassigned              = pmesh.AddressUnassigned
	AddressUnicast                 = pmesh.AddressUnicast
	AddressVirtual                 = pmesh.AddressVirtual
	AddressGroup                   = pmesh.AddressGroup
)

// Deprecated: use the errors in pkg.si-go.dev/drivers/protocol/bluetooth/mesh. These are the same values.
var (
	ErrInvalidPDU    = pmesh.ErrInvalidPDU
	ErrNIDMismatch   = pmesh.ErrNIDMismatch
	ErrAIDMismatch   = pmesh.ErrAIDMismatch
	ErrMICMismatch   = pmesh.ErrMICMismatch
	ErrReplay        = pmesh.ErrReplay
	ErrDuplicate     = pmesh.ErrDuplicate
	ErrUnprovisioned = pmesh.ErrUnprovisioned
	ErrPayloadTooBig = pmesh.ErrPayloadTooBig
	ErrIncompleteSeg = pmesh.ErrIncompleteSeg
)

// Deprecated: use pmesh.ClassifyAddress.
func ClassifyAddress(addr uint16) AddressType {
	return pmesh.ClassifyAddress(addr)
}

// Deprecated: use pmesh.EncodeOpcode.
func EncodeOpcode(opcode uint32, dst []byte) (int, error) {
	return pmesh.EncodeOpcode(opcode, dst)
}

// Deprecated: use pmesh.DecodeOpcode.
func DecodeOpcode(accessPayload []byte) (opcode uint32, params []byte, err error) {
	return pmesh.DecodeOpcode(accessPayload)
}

// Deprecated: use pmesh.PBAdvFCS.
func PBAdvFCS(data []byte) uint8 {
	return pmesh.PBAdvFCS(data)
}

// Deprecated: use pmesh.BuildPBAdvTransactionStart.
func BuildPBAdvTransactionStart(linkID uint32, txNum uint8, provPDU []byte, dst []byte) ([]byte, error) {
	return pmesh.BuildPBAdvTransactionStart(linkID, txNum, provPDU, dst)
}
