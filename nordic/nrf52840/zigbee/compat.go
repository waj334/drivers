// Package zigbee binds the portable Zigbee PRO / 3.0 stack
// (pkg.si-go.dev/drivers/protocol/zigbee) to the nRF52840 IEEE 802.15.4 radio
// and the NRF_ECB AES engine.
//
// The aliases and forwarders below keep existing imports of this package
// compiling; new code should import protocol/zigbee directly.
package zigbee

import pzigbee "pkg.si-go.dev/drivers/protocol/zigbee"

// Deprecated: use the types in pkg.si-go.dev/drivers/protocol/zigbee.
type (
	Beacon        = pzigbee.Beacon
	NWKFrame      = pzigbee.NWKFrame
	APSFrame      = pzigbee.APSFrame
	ZCLFrame      = pzigbee.ZCLFrame
	NetworkConfig = pzigbee.NetworkConfig
	ZCLPacket     = pzigbee.ZCLPacket
)

// Deprecated: use the constants in pkg.si-go.dev/drivers/protocol/zigbee.
const (
	ProtocolVersionZigbeePRO      = pzigbee.ProtocolVersionZigbeePRO
	StackProfileZigbeePRO         = pzigbee.StackProfileZigbeePRO
	CoordinatorShortAddr          = pzigbee.CoordinatorShortAddr
	BroadcastAllRoutersCoord      = pzigbee.BroadcastAllRoutersCoord
	BroadcastRxOnWhenIdle         = pzigbee.BroadcastRxOnWhenIdle
	BroadcastAllDevices           = pzigbee.BroadcastAllDevices
	DefaultRadius                 = pzigbee.DefaultRadius
	NWKFrameData                  = pzigbee.NWKFrameData
	NWKFrameCommand               = pzigbee.NWKFrameCommand
	NWKKeyIDDataKey               = pzigbee.NWKKeyIDDataKey
	NWKKeyIDNetworkKey            = pzigbee.NWKKeyIDNetworkKey
	NWKKeyIDKeyTransport          = pzigbee.NWKKeyIDKeyTransport
	NWKKeyIDKeyLoad               = pzigbee.NWKKeyIDKeyLoad
	ProfileZigbeeDeviceObject     = pzigbee.ProfileZigbeeDeviceObject
	ProfileHomeAutomation         = pzigbee.ProfileHomeAutomation
	ProfileLightLink              = pzigbee.ProfileLightLink
	ClusterBasic                  = pzigbee.ClusterBasic
	ClusterPowerConfiguration     = pzigbee.ClusterPowerConfiguration
	ClusterIdentify               = pzigbee.ClusterIdentify
	ClusterGroups                 = pzigbee.ClusterGroups
	ClusterScenes                 = pzigbee.ClusterScenes
	ClusterOnOff                  = pzigbee.ClusterOnOff
	ClusterLevelControl           = pzigbee.ClusterLevelControl
	ClusterTemperatureMeasurement = pzigbee.ClusterTemperatureMeasurement
	ClusterRelativeHumidity       = pzigbee.ClusterRelativeHumidity
	ZCLCmdReadAttributes          = pzigbee.ZCLCmdReadAttributes
	ZCLCmdReadAttributesResponse  = pzigbee.ZCLCmdReadAttributesResponse
	ZCLCmdWriteAttributes         = pzigbee.ZCLCmdWriteAttributes
	ZCLCmdReportAttributes        = pzigbee.ZCLCmdReportAttributes
	ZCLCmdDefaultResponse         = pzigbee.ZCLCmdDefaultResponse
	ZCLCmdOnOffOff                = pzigbee.ZCLCmdOnOffOff
	ZCLCmdOnOffOn                 = pzigbee.ZCLCmdOnOffOn
	ZCLCmdOnOffToggle             = pzigbee.ZCLCmdOnOffToggle
	ZCLTypeBoolean                = pzigbee.ZCLTypeBoolean
	ZCLTypeUint8                  = pzigbee.ZCLTypeUint8
	ZCLTypeUint16                 = pzigbee.ZCLTypeUint16
	ZCLTypeInt16                  = pzigbee.ZCLTypeInt16
	ZCLTypeCharString             = pzigbee.ZCLTypeCharString
	APSDeliveryUnicast            = pzigbee.APSDeliveryUnicast
	APSDeliveryBroadcast          = pzigbee.APSDeliveryBroadcast
	APSDeliveryGroup              = pzigbee.APSDeliveryGroup
)

// Deprecated: use the errors in pkg.si-go.dev/drivers/protocol/zigbee. These are the same values.
var (
	ErrFrameTooLarge  = pzigbee.ErrFrameTooLarge
	ErrMalformedFrame = pzigbee.ErrMalformedFrame
	ErrAuthFailed     = pzigbee.ErrAuthFailed
)

// Deprecated: use the variables in pkg.si-go.dev/drivers/protocol/zigbee. These are copies:
// assigning to them does not change the portable package.
var (
	DefaultTrustCenterLinkKey = pzigbee.DefaultTrustCenterLinkKey
)

// Deprecated: use pzigbee.EncodeBeacon.
func EncodeBeacon(b *Beacon, dst []byte) (int, error) {
	return pzigbee.EncodeBeacon(b, dst)
}

// Deprecated: use pzigbee.DecodeBeacon.
func DecodeBeacon(src []byte) (Beacon, error) {
	return pzigbee.DecodeBeacon(src)
}

// Deprecated: use pzigbee.EncodeAPSFrame.
func EncodeAPSFrame(a *APSFrame, dst []byte) (int, error) {
	return pzigbee.EncodeAPSFrame(a, dst)
}

// Deprecated: use pzigbee.DecodeAPSFrame.
func DecodeAPSFrame(src []byte) (APSFrame, error) {
	return pzigbee.DecodeAPSFrame(src)
}

// Deprecated: use pzigbee.EncodeZCLFrame.
func EncodeZCLFrame(z *ZCLFrame, dst []byte) (int, error) {
	return pzigbee.EncodeZCLFrame(z, dst)
}

// Deprecated: use pzigbee.DecodeZCLFrame.
func DecodeZCLFrame(src []byte) (ZCLFrame, error) {
	return pzigbee.DecodeZCLFrame(src)
}

// Deprecated: use pzigbee.DefaultNetworkConfig.
func DefaultNetworkConfig() NetworkConfig {
	return pzigbee.DefaultNetworkConfig()
}
