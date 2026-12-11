package zigbee

import (
	"encoding/binary"
	"sync"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

// Standard Zigbee Application Profiles, Cluster IDs, and ZCL Commands/Data Types.
const (
	ProfileZigbeeDeviceObject uint16 = 0x0000 // ZDO
	ProfileHomeAutomation     uint16 = 0x0104 // ZHA / Zigbee 3.0 Application Profile
	ProfileLightLink          uint16 = 0xC05E

	ClusterBasic                  uint16 = 0x0000
	ClusterPowerConfiguration     uint16 = 0x0001
	ClusterIdentify               uint16 = 0x0003
	ClusterGroups                 uint16 = 0x0004
	ClusterScenes                 uint16 = 0x0005
	ClusterOnOff                  uint16 = 0x0006
	ClusterLevelControl           uint16 = 0x0008
	ClusterTemperatureMeasurement uint16 = 0x0402
	ClusterRelativeHumidity       uint16 = 0x0405

	// ZCL Global Commands (FrameType = 0x00)
	ZCLCmdReadAttributes         uint8 = 0x00
	ZCLCmdReadAttributesResponse uint8 = 0x01
	ZCLCmdWriteAttributes        uint8 = 0x02
	ZCLCmdReportAttributes       uint8 = 0x0A
	ZCLCmdDefaultResponse        uint8 = 0x0B

	// ZCL On/Off Cluster-Specific Commands (Cluster 0x0006, FrameType = 0x01)
	ZCLCmdOnOffOff    uint8 = 0x00
	ZCLCmdOnOffOn     uint8 = 0x01
	ZCLCmdOnOffToggle uint8 = 0x02

	// ZCL Attribute Data Types
	ZCLTypeBoolean    uint8 = 0x10
	ZCLTypeUint8      uint8 = 0x20
	ZCLTypeUint16     uint8 = 0x21
	ZCLTypeInt16      uint8 = 0x29
	ZCLTypeCharString uint8 = 0x42
)

// APS delivery modes (bits 3:2 of APS Frame Control).
const (
	APSDeliveryUnicast   uint8 = 0x00
	APSDeliveryBroadcast uint8 = 0x02
	APSDeliveryGroup     uint8 = 0x03
)

// APSFrame represents a Zigbee Application Support Sub-layer (APS) Data frame.
type APSFrame struct {
	DeliveryMode uint8
	AckRequest   bool
	DstEndpoint  uint8
	GroupAddr    uint16
	ClusterID    uint16
	ProfileID    uint16
	SrcEndpoint  uint8
	Counter      uint8
	Payload      []byte
}

// EncodeAPSFrame serializes a Zigbee APS Data frame into dst.
func EncodeAPSFrame(a *APSFrame, dst []byte) (int, error) {
	if len(dst) < 8+len(a.Payload) {
		return 0, ErrFrameTooLarge
	}
	fc := (a.DeliveryMode & 0x03) << 2 // FrameType = 00 (Data)
	if a.AckRequest {
		fc |= 1 << 6
	}
	dst[0] = fc
	p := 1
	if a.DeliveryMode == APSDeliveryGroup {
		binary.LittleEndian.PutUint16(dst[p:p+2], a.GroupAddr)
		p += 2
	} else {
		dst[p] = a.DstEndpoint
		p++
	}
	binary.LittleEndian.PutUint16(dst[p:p+2], a.ClusterID)
	binary.LittleEndian.PutUint16(dst[p+2:p+4], a.ProfileID)
	dst[p+4] = a.SrcEndpoint
	dst[p+5] = a.Counter
	p += 6
	copy(dst[p:], a.Payload)
	return p + len(a.Payload), nil
}

// DecodeAPSFrame parses a Zigbee APS Data frame from src.
func DecodeAPSFrame(src []byte) (APSFrame, error) {
	var out APSFrame
	if len(src) < 8 || (src[0]&0x03) != 0x00 {
		return out, ErrMalformedFrame
	}
	fc := src[0]
	out.DeliveryMode = (fc >> 2) & 0x03
	out.AckRequest = (fc & (1 << 6)) != 0
	p := 1
	if out.DeliveryMode == APSDeliveryGroup {
		if len(src) < 9 {
			return out, ErrMalformedFrame
		}
		out.GroupAddr = binary.LittleEndian.Uint16(src[p : p+2])
		p += 2
	} else {
		out.DstEndpoint = src[p]
		p++
	}
	out.ClusterID = binary.LittleEndian.Uint16(src[p : p+2])
	out.ProfileID = binary.LittleEndian.Uint16(src[p+2 : p+4])
	out.SrcEndpoint = src[p+4]
	out.Counter = src[p+5]
	p += 6
	out.Payload = make([]byte, len(src)-p)
	copy(out.Payload, src[p:])
	return out, nil
}

// ZCLFrame represents a Zigbee Cluster Library (ZCL) command or attribute frame.
type ZCLFrame struct {
	ClusterSpecific        bool
	ManufacturerSpecific   bool
	ServerToClient         bool
	DisableDefaultResponse bool
	ManufacturerCode       uint16
	SeqNum                 uint8
	CommandID              uint8
	Payload                []byte
}

// EncodeZCLFrame serializes a ZCL frame into dst.
func EncodeZCLFrame(z *ZCLFrame, dst []byte) (int, error) {
	hdrLen := 3
	if z.ManufacturerSpecific {
		hdrLen = 5
	}
	if len(dst) < hdrLen+len(z.Payload) {
		return 0, ErrFrameTooLarge
	}
	var fc byte
	if z.ClusterSpecific {
		fc |= 0x01
	}
	if z.ManufacturerSpecific {
		fc |= 1 << 2
	}
	if z.ServerToClient {
		fc |= 1 << 3
	}
	if z.DisableDefaultResponse {
		fc |= 1 << 4
	}
	dst[0] = fc
	p := 1
	if z.ManufacturerSpecific {
		binary.LittleEndian.PutUint16(dst[p:p+2], z.ManufacturerCode)
		p += 2
	}
	dst[p] = z.SeqNum
	dst[p+1] = z.CommandID
	p += 2
	copy(dst[p:], z.Payload)
	return p + len(z.Payload), nil
}

// DecodeZCLFrame parses a ZCL frame from src.
func DecodeZCLFrame(src []byte) (ZCLFrame, error) {
	var out ZCLFrame
	if len(src) < 3 {
		return out, ErrMalformedFrame
	}
	fc := src[0]
	out.ClusterSpecific = (fc & 0x03) == 0x01
	out.ManufacturerSpecific = (fc & (1 << 2)) != 0
	out.ServerToClient = (fc & (1 << 3)) != 0
	out.DisableDefaultResponse = (fc & (1 << 4)) != 0
	p := 1
	if out.ManufacturerSpecific {
		if len(src) < 5 {
			return out, ErrMalformedFrame
		}
		out.ManufacturerCode = binary.LittleEndian.Uint16(src[p : p+2])
		p += 2
	}
	out.SeqNum = src[p]
	out.CommandID = src[p+1]
	p += 2
	out.Payload = make([]byte, len(src)-p)
	copy(out.Payload, src[p:])
	return out, nil
}

// NetworkConfig configures a Zigbee PRO / 3.0 node's network parameters and keys.
type NetworkConfig struct {
	ExtendedPANID [8]byte
	NetworkKey    [16]byte
	KeySeqNum     uint8
	LinkKey       [16]byte
	Endpoint      uint8
}

// DefaultNetworkConfig returns a Zigbee 3.0 test network configuration using
// DefaultTrustCenterLinkKey ("ZigBeeAlliance09") and Endpoint 1.
func DefaultNetworkConfig() NetworkConfig {
	return NetworkConfig{
		ExtendedPANID: [8]byte{0xDD, 0xDD, 0xDD, 0xDD, 0xDD, 0xDD, 0xDD, 0xDD},
		NetworkKey:    [16]byte{0x01, 0x03, 0x05, 0x07, 0x09, 0x0B, 0x0D, 0x0F, 0x00, 0x02, 0x04, 0x06, 0x08, 0x0A, 0x0C, 0x0D},
		KeySeqNum:     0,
		LinkKey:       DefaultTrustCenterLinkKey,
		Endpoint:      1,
	}
}

// ZCLPacket bundles a received ZCL frame alongside its APS and NWK addressing metadata.
type ZCLPacket struct {
	SrcShort    uint16
	SrcIEEE     [8]byte
	DstShort    uint16
	SrcEndpoint uint8
	DstEndpoint uint8
	ProfileID   uint16
	ClusterID   uint16
	ZCL         ZCLFrame
	RSSI        int8
}

// Node executes the Zigbee PRO / 3.0 NWK + APS + ZCL protocol stack over a
// generic ieee802154.Link without interface call dispatch.
type Node[LinkT ieee802154.Link, B aes.Block] struct {
	mu          sync.Mutex
	link        LinkT
	cfg         NetworkConfig
	nwkSeq      uint8
	nwkFrameCtr uint32
	apsCounter  uint8
	zclSeq      uint8
	block       B
}

// NewNode constructs a Zigbee PRO / 3.0 Node attached to an IEEE 802.15.4 Link.
func NewNode[LinkT ieee802154.Link, B aes.Block](link LinkT, block B, cfg NetworkConfig) *Node[LinkT, B] {
	if cfg.Endpoint == 0 {
		cfg.Endpoint = 1
	}
	return &Node[LinkT, B]{
		link:  link,
		block: block,
		cfg:   cfg,
	}
}

// SendZCL encapsulates a ZCLFrame inside an APS Data frame, encrypts it in a
// Zigbee PRO Security Level 5 NWK frame, and transmits it over IEEE 802.15.4.
func (n *Node[LinkT, B]) SendZCL(dstShort uint16, dstEndpoint uint8, profileID, clusterID uint16, zcl ZCLFrame) error {
	n.mu.Lock()
	if zcl.SeqNum == 0 {
		n.zclSeq++
		zcl.SeqNum = n.zclSeq
	}
	n.mu.Unlock()

	var zclBuf [96]byte
	zLen, err := EncodeZCLFrame(&zcl, zclBuf[:])
	if err != nil {
		return err
	}
	return n.sendAPS(dstShort, dstEndpoint, 0, profileID, clusterID, zclBuf[:zLen])
}

// sendAPS sends payload as an APS data frame from srcEndpoint (0 selects
// the configured endpoint) to dstEndpoint on dstShort, inside a Security
// Level 5 NWK frame. dstShort may be a unicast address or one of the
// broadcast addresses 0xFFFC, 0xFFFD and 0xFFFF. It returns when the link
// has transmitted the MAC frame.
func (n *Node[LinkT, B]) sendAPS(dstShort uint16, dstEndpoint, srcEndpoint uint8, profileID, clusterID uint16, payload []byte) error {
	n.mu.Lock()
	apsCtr := n.apsCounter
	n.apsCounter++
	nwkSeq := n.nwkSeq
	n.nwkSeq++
	nwkFC := n.nwkFrameCtr
	n.nwkFrameCtr++
	if srcEndpoint == 0 {
		srcEndpoint = n.cfg.Endpoint
	}
	netKey := n.cfg.NetworkKey
	keySeq := n.cfg.KeySeqNum
	n.mu.Unlock()

	delivery := APSDeliveryUnicast
	if dstShort >= BroadcastAllRoutersCoord {
		delivery = APSDeliveryBroadcast
	}
	aps := APSFrame{
		DeliveryMode: delivery,
		DstEndpoint:  dstEndpoint,
		ClusterID:    clusterID,
		ProfileID:    profileID,
		SrcEndpoint:  srcEndpoint,
		Counter:      apsCtr,
		Payload:      payload,
	}
	var apsBuf [108]byte
	aLen, err := EncodeAPSFrame(&aps, apsBuf[:])
	if err != nil {
		return err
	}

	srcShort := n.link.ShortAddr()
	srcIEEE := n.link.ExtendedAddr()
	nwk := NWKFrame{
		FrameType:    NWKFrameData,
		Security:     true,
		DstShort:     dstShort,
		SrcShort:     srcShort,
		Radius:       DefaultRadius,
		SeqNum:       nwkSeq,
		FrameCounter: nwkFC,
		AuxSrcIEEE:   srcIEEE,
		KeySeqNum:    keySeq,
		Payload:      apsBuf[:aLen],
	}
	var nwkBuf [ieee802154.MaxMACFrameLen]byte
	nLen, err := EncodeNWKFrame(n.block, &nwk, netKey, nwkBuf[:])
	if err != nil {
		return err
	}

	pan := n.link.PANID()
	macDst := dstShort
	if dstShort >= BroadcastAllRoutersCoord {
		macDst = ieee802154.BroadcastShortAddr
	}
	macFrame := ieee802154.Frame{
		Type:             ieee802154.FrameData,
		AckRequest:       macDst != ieee802154.BroadcastShortAddr,
		PANIDCompression: true,
		Version:          0, // Zigbee 802.15.4-2003 MAC header compatibility
		Seq:              n.link.NextSeq(),
		DstMode:          ieee802154.AddrShort,
		DstPANID:         pan,
		DstShort:         macDst,
		SrcMode:          ieee802154.AddrShort,
		SrcPANID:         pan,
		SrcShort:         srcShort,
		Payload:          nwkBuf[:nLen],
	}
	return n.link.TransmitFrame(&macFrame)
}

// SendOnOff transmits a ZCL On/Off cluster command (Off=0x00, On=0x01, Toggle=0x02)
// under the Zigbee Home Automation / Zigbee 3.0 profile (0x0104).
func (n *Node[LinkT, B]) SendOnOff(dstShort uint16, dstEndpoint uint8, cmd uint8) error {
	return n.SendZCL(dstShort, dstEndpoint, ProfileHomeAutomation, ClusterOnOff, ZCLFrame{
		ClusterSpecific:        true,
		DisableDefaultResponse: true,
		CommandID:              cmd,
	})
}

// ReportTemperatureCentiC transmits a ZCL Temperature Measurement (0x0402)
// Report Attributes (0x0A) message for Attribute 0x0000 (MeasuredValue in 0.01 C).
func (n *Node[LinkT, B]) ReportTemperatureCentiC(dstShort uint16, dstEndpoint uint8, centiCelsius int16) error {
	var attr [5]byte
	binary.LittleEndian.PutUint16(attr[0:2], 0x0000) // AttrID = MeasuredValue
	attr[2] = ZCLTypeInt16
	binary.LittleEndian.PutUint16(attr[3:5], uint16(centiCelsius))
	return n.SendZCL(dstShort, dstEndpoint, ProfileHomeAutomation, ClusterTemperatureMeasurement, ZCLFrame{
		ClusterSpecific:        false,
		ServerToClient:         true,
		DisableDefaultResponse: true,
		CommandID:              ZCLCmdReportAttributes,
		Payload:                attr[:],
	})
}

// ReceiveZCL listens on the IEEE 802.15.4 link up to timeout, decrypts incoming
// Zigbee PRO NWK Security Level 5 frames, and decodes APS + ZCL headers.
func (n *Node[LinkT, B]) ReceiveZCL(timeout time.Duration) (ZCLPacket, error) {
	deadline := time.Now().Add(timeout)
	for {
		ind, err := n.receiveAPS(deadline)
		if err != nil {
			return ZCLPacket{}, err
		}
		zcl, err := DecodeZCLFrame(ind.APS.Payload)
		if err != nil {
			continue
		}
		return ZCLPacket{
			SrcShort:    ind.NWK.SrcShort,
			SrcIEEE:     ind.NWK.AuxSrcIEEE,
			DstShort:    ind.NWK.DstShort,
			SrcEndpoint: ind.APS.SrcEndpoint,
			DstEndpoint: ind.APS.DstEndpoint,
			ProfileID:   ind.APS.ProfileID,
			ClusterID:   ind.APS.ClusterID,
			ZCL:         zcl,
			RSSI:        ind.RSSI,
		}, nil
	}
}

// apsIndication is one received, authenticated APS data frame with the NWK
// and MAC metadata it arrived with.
type apsIndication struct {
	NWK    NWKFrame
	APS    APSFrame
	MACDst uint16
	RSSI   int8
	LQI    uint8
}

// receiveAPS returns the next secured NWK data frame carrying an APS frame,
// skipping anything that does not decode. It returns ieee802154.ErrTimeout
// when deadline passes.
func (n *Node[LinkT, B]) receiveAPS(deadline time.Time) (apsIndication, error) {
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return apsIndication{}, ieee802154.ErrTimeout
		}
		f, err := n.link.ReceiveFrame(rem)
		if err != nil {
			return apsIndication{}, err
		}
		if f.Type != ieee802154.FrameData || len(f.Payload) == 0 {
			continue
		}

		n.mu.Lock()
		netKey := n.cfg.NetworkKey
		n.mu.Unlock()

		nwk, err := DecodeNWKFrame(n.block, f.Payload, netKey)
		if err != nil || nwk.FrameType != NWKFrameData {
			continue
		}
		aps, err := DecodeAPSFrame(nwk.Payload)
		if err != nil {
			continue
		}
		return apsIndication{NWK: nwk, APS: aps, MACDst: f.DstShort, RSSI: f.RSSI, LQI: f.LQI}, nil
	}
}
