package thread

import (
	"encoding/binary"
	"sync"
	"time"

	"pkg.si-go.dev/chip/core/hal/aes"
	"pkg.si-go.dev/drivers/protocol/ieee802154"
)

// Thread MLE Command types (Thread 1.3 Specification §4.5).
const (
	MLECmdLinkRequest          uint8 = 0
	MLECmdLinkAccept           uint8 = 1
	MLECmdLinkAcceptAndRequest uint8 = 2
	MLECmdAdvertisement        uint8 = 4
	MLECmdParentRequest        uint8 = 9
	MLECmdParentResponse       uint8 = 10
	MLECmdChildIDRequest       uint8 = 11
	MLECmdChildIDResponse      uint8 = 12
)

// Thread MLE TLV types (Thread 1.3 Specification §4.6).
const (
	TLVSourceAddress         uint8 = 1
	TLVMode                  uint8 = 2
	TLVTimeout               uint8 = 3
	TLVChallenge             uint8 = 4
	TLVResponse              uint8 = 5
	TLVLinkLayerFrameCounter uint8 = 6
	TLVMLEFrameCounter       uint8 = 8
	TLVRoute64               uint8 = 9
	TLVLeaderData            uint8 = 11
	TLVScanMask              uint8 = 14
	TLVVersion               uint8 = 17

	ThreadProtocolVersion uint16 = 4 // Thread 1.3
)

// MLESecuritySuite selects MLE payload encryption.
const (
	MLESecSuite154  uint8 = 0x00 // IEEE 802.15.4-2006 AES-128-CCM* (Level 5 Enc-MIC-32)
	MLESecSuiteNone uint8 = 0xFF
)

// Minimal self-contained SHA-256 + HMAC-SHA256 for Thread MasterKey -> (MLEKey, MACKey)
// derivation (Thread 1.3 §7.1.2) without pulling heavy host OS packages onto bare-metal Cortex-M4.
var sha256K = [64]uint32{
	0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
	0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
	0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
	0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
	0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
	0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
	0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
	0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
}

func rotr32(x uint32, n uint) uint32 { return (x >> n) | (x << (32 - n)) }

func sumSHA256(data []byte) [32]byte {
	h := [8]uint32{
		0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
		0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
	}

	bitLen := uint64(len(data)) * 8
	padLen := (56 - (len(data)+1)%64 + 64) % 64
	total := len(data) + 1 + padLen + 8
	buf := make([]byte, total)
	copy(buf, data)
	buf[len(data)] = 0x80
	binary.BigEndian.PutUint64(buf[total-8:], bitLen)

	var w [64]uint32
	for off := 0; off < total; off += 64 {
		for i := 0; i < 16; i++ {
			w[i] = binary.BigEndian.Uint32(buf[off+i*4 : off+i*4+4])
		}
		for i := 16; i < 64; i++ {
			s0 := rotr32(w[i-15], 7) ^ rotr32(w[i-15], 18) ^ (w[i-15] >> 3)
			s1 := rotr32(w[i-2], 17) ^ rotr32(w[i-2], 19) ^ (w[i-2] >> 10)
			w[i] = w[i-16] + s0 + w[i-7] + s1
		}
		a, b, c, d, e, f, g, hh := h[0], h[1], h[2], h[3], h[4], h[5], h[6], h[7]
		for i := 0; i < 64; i++ {
			S1 := rotr32(e, 6) ^ rotr32(e, 11) ^ rotr32(e, 25)
			ch := (e & f) ^ ((^e) & g)
			temp1 := hh + S1 + ch + sha256K[i] + w[i]
			S0 := rotr32(a, 2) ^ rotr32(a, 13) ^ rotr32(a, 22)
			maj := (a & b) ^ (a & c) ^ (b & c)
			temp2 := S0 + maj
			hh = g
			g = f
			f = e
			e = d + temp1
			d = c
			c = b
			b = a
			a = temp1 + temp2
		}
		h[0] += a
		h[1] += b
		h[2] += c
		h[3] += d
		h[4] += e
		h[5] += f
		h[6] += g
		h[7] += hh
	}

	var out [32]byte
	for i := 0; i < 8; i++ {
		binary.BigEndian.PutUint32(out[i*4:(i+1)*4], h[i])
	}
	return out
}

func hmacSHA256(key, msg []byte) [32]byte {
	var kBlock [64]byte
	if len(key) > 64 {
		kh := sumSHA256(key)
		copy(kBlock[:], kh[:])
	} else {
		copy(kBlock[:], key)
	}
	inBuf := make([]byte, 64+len(msg))
	for i := 0; i < 64; i++ {
		inBuf[i] = kBlock[i] ^ 0x36
	}
	copy(inBuf[64:], msg)
	inner := sumSHA256(inBuf)

	var outBuf [64 + 32]byte
	for i := 0; i < 64; i++ {
		outBuf[i] = kBlock[i] ^ 0x5C
	}
	copy(outBuf[64:], inner[:])
	return sumSHA256(outBuf[:])
}

// DeriveThreadKeys derives the 128-bit MLE Key and 128-bit IEEE 802.15.4 MAC Key
// from a 128-bit Thread Network Master Key and 32-bit Key Sequence Counter
// per Thread 1.3 Specification §7.1.2: HMAC-SHA256(MasterKey, KeySeqCounter || "Thread"),
// MLE Key = first 16 bytes, MAC Key = last 16 bytes.
func DeriveThreadKeys(masterKey [16]byte, keySequence uint32) (mleKey [16]byte, macKey [16]byte) {
	// HMAC input: key sequence (big-endian) || "Thread" (Thread 1.3 §7.1.2;
	// OpenThread KeyManager::ComputeKeys).
	in := [10]byte{4: 'T', 5: 'h', 6: 'r', 7: 'e', 8: 'a', 9: 'd'}
	binary.BigEndian.PutUint32(in[0:4], keySequence)
	digest := hmacSHA256(masterKey[:], in[:])
	copy(mleKey[:], digest[0:16])
	copy(macKey[:], digest[16:32])
	return mleKey, macKey
}

// TLV represents a Thread MLE Type-Length-Value element.
type TLV struct {
	Type  uint8
	Value []byte
}

// LeaderData holds the 8-byte Thread Leader Data TLV payload.
type LeaderData struct {
	PartitionID       uint32
	Weighting         uint8
	DataVersion       uint8
	StableDataVersion uint8
	LeaderRouterID    uint8
}

// EncodeLeaderDataTLV builds a Thread TLVLeaderData (type 11, length 8).
func EncodeLeaderDataTLV(ld LeaderData) TLV {
	v := make([]byte, 8)
	binary.BigEndian.PutUint32(v[0:4], ld.PartitionID)
	v[4] = ld.Weighting
	v[5] = ld.DataVersion
	v[6] = ld.StableDataVersion
	v[7] = ld.LeaderRouterID
	return TLV{Type: TLVLeaderData, Value: v}
}

// EncodeTLVs serializes a slice of Thread MLE TLVs into dst.
func EncodeTLVs(tlvs []TLV, dst []byte) (int, error) {
	p := 0
	for _, t := range tlvs {
		if len(t.Value) >= 255 || p+2+len(t.Value) > len(dst) {
			return 0, ErrPacketTooLarge
		}
		dst[p] = t.Type
		dst[p+1] = byte(len(t.Value))
		copy(dst[p+2:], t.Value)
		p += 2 + len(t.Value)
	}
	return p, nil
}

// DecodeTLVs parses Thread MLE TLVs from src.
func DecodeTLVs(src []byte) ([]TLV, error) {
	var out []TLV
	p := 0
	for p < len(src) {
		if p+2 > len(src) {
			return nil, ErrMalformedPacket
		}
		typ := src[p]
		ln := int(src[p+1])
		p += 2
		if p+ln > len(src) {
			return nil, ErrMalformedPacket
		}
		val := make([]byte, ln)
		copy(val, src[p:p+ln])
		out = append(out, TLV{Type: typ, Value: val})
		p += ln
	}
	return out, nil
}

// MLEMessage represents a Thread Mesh Link Establishment message carried over UDP port 19788.
type MLEMessage struct {
	Command      uint8
	KeySequence  uint32
	KeyIndex     uint8
	FrameCounter uint32
	TLVs         []TLV
}

// EncodeMLEMessage formats and AES-128-CCM*-encrypts an MLE UDP payload (Security Suite 0x00,
// KeyIdMode 2, SecurityLevel 5 Enc-MIC-32, authenticating SrcIPv6 || DstIPv6 || AuxSecHdr as AAD).
func EncodeMLEMessage[B aes.Block](b B, msg *MLEMessage, mleKey [16]byte, srcIP, dstIP [16]byte, dst []byte) (int, error) {
	// Security Suite (1B = 0x00) + AuxSecHdr (1B SC + 4B FrameCounter + 4B KeySource + 1B KeyIndex = 10B) = 11B header.
	if len(dst) < 16 {
		return 0, ErrPacketTooLarge
	}
	dst[0] = MLESecSuite154
	sc := byte(ieee802154.SecEncMIC32) | (byte(ieee802154.KeyIDSource4) << 3)
	dst[1] = sc
	binary.LittleEndian.PutUint32(dst[2:6], msg.FrameCounter)
	binary.BigEndian.PutUint32(dst[6:10], msg.KeySequence)
	keyIdx := msg.KeyIndex
	if keyIdx == 0 {
		keyIdx = byte((msg.KeySequence & 0x7F) + 1)
	}
	dst[10] = keyIdx

	var plain [256]byte
	plain[0] = msg.Command
	tlvLen, err := EncodeTLVs(msg.TLVs, plain[1:])
	if err != nil {
		return 0, err
	}
	plainLen := 1 + tlvLen

	// AAD = SrcIPv6 || DstIPv6 || AuxSecHdr (dst[1..11]), as OpenThread
	// Mle::ProcessMessageSecurity authenticates it.
	var aad [42]byte
	copy(aad[0:16], srcIP[:])
	copy(aad[16:32], dstIP[:])
	copy(aad[32:42], dst[1:11])

	var srcIID [8]byte
	copy(srcIID[:], srcIP[8:16])
	srcExt := IIDToEUI64(srcIID)
	nonce := ieee802154.BuildCCMNonce(srcExt, msg.FrameCounter, ieee802154.SecEncMIC32)

	enc, err := aes.CCMSeal(b, mleKey, nonce[:], aad[:], plain[:plainLen], 4, dst[11:])
	if err != nil {
		return 0, err
	}
	return 11 + len(enc), nil
}

// DecodeMLEMessage authenticates and decrypts an MLE UDP payload.
func DecodeMLEMessage[B aes.Block](b B, udpPayload []byte, mleKey [16]byte, srcIP, dstIP [16]byte) (MLEMessage, error) {
	var out MLEMessage
	if len(udpPayload) < 1 {
		return out, ErrMalformedPacket
	}
	if udpPayload[0] == MLESecSuiteNone {
		if len(udpPayload) < 2 {
			return out, ErrMalformedPacket
		}
		out.Command = udpPayload[1]
		tlvs, err := DecodeTLVs(udpPayload[2:])
		out.TLVs = tlvs
		return out, err
	}
	if udpPayload[0] != MLESecSuite154 || len(udpPayload) < 11+1+4 {
		return out, ErrMalformedPacket
	}
	sc := udpPayload[1]
	if ieee802154.SecurityLevel(sc&0x07) != ieee802154.SecEncMIC32 ||
		ieee802154.KeyIDMode((sc>>3)&0x03) != ieee802154.KeyIDSource4 {
		return out, ErrMalformedPacket
	}
	out.FrameCounter = binary.LittleEndian.Uint32(udpPayload[2:6])
	out.KeySequence = binary.BigEndian.Uint32(udpPayload[6:10])
	out.KeyIndex = udpPayload[10]

	var aad [42]byte
	copy(aad[0:16], srcIP[:])
	copy(aad[16:32], dstIP[:])
	copy(aad[32:42], udpPayload[1:11])

	var srcIID [8]byte
	copy(srcIID[:], srcIP[8:16])
	srcExt := IIDToEUI64(srcIID)
	nonce := ieee802154.BuildCCMNonce(srcExt, out.FrameCounter, ieee802154.SecEncMIC32)

	plain := make([]byte, len(udpPayload)-11)
	dec, err := aes.CCMOpen(b, mleKey, nonce[:], aad[:], udpPayload[11:], 4, plain)
	if err == aes.ErrAuthFailed {
		return out, ErrAuthFailed
	}
	if err != nil {
		return out, err
	}
	if len(dec) < 1 {
		return out, ErrMalformedPacket
	}
	out.Command = dec[0]
	tlvs, err := DecodeTLVs(dec[1:])
	out.TLVs = tlvs
	return out, err
}

// NetworkConfig configures a Thread 1.3 node's credentials and mesh-local parameters.
type NetworkConfig struct {
	NetworkName     string
	MasterKey       [16]byte
	KeySequence     uint32
	MeshLocalPrefix [8]byte // e.g. fdde:ad00:beef:0000::/64
	RLOC16          uint16
	PartitionID     uint32
}

// DefaultNetworkConfig returns OpenThread-compatible lab defaults (Channel 15, PAN 0x1234,
// MasterKey 00112233445566778899aabbccddeeff, MeshLocalPrefix fdde:ad00:beef:0000::/64).
func DefaultNetworkConfig() NetworkConfig {
	return NetworkConfig{
		NetworkName:     "SiGoThread",
		MasterKey:       [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF},
		KeySequence:     0,
		MeshLocalPrefix: [8]byte{0xFD, 0xDE, 0xAD, 0x00, 0xBE, 0xEF, 0x00, 0x00},
		RLOC16:          MakeRLOC16(1, 0),
		PartitionID:     0x5369476F,
	}
}

// Node runs the Thread 1.3 6LoWPAN + UDP + MLE adaptation stack over a generic
// ieee802154.Link without interface call dispatch.
type Node[LinkT ieee802154.Link, B aes.Block] struct {
	mu          sync.Mutex
	link        LinkT
	netCfg      NetworkConfig
	mleKey      [16]byte
	macKey      [16]byte
	macFrameCtr uint32
	mleFrameCtr uint32
	fragTag     uint16
	reasm       Reassembler
	block       B
}

// NewNode binds a Thread 1.3 Node to an IEEE 802.15.4 Link.
func NewNode[LinkT ieee802154.Link, B aes.Block](link LinkT, block B, cfg NetworkConfig) *Node[LinkT, B] {
	mleKey, macKey := DeriveThreadKeys(cfg.MasterKey, cfg.KeySequence)
	return &Node[LinkT, B]{
		link:   link,
		block:  block,
		netCfg: cfg,
		mleKey: mleKey,
		macKey: macKey,
	}
}

// LinkLocalIPv6 returns the node's fe80::/64 link-local IPv6 address.
func (n *Node[LinkT, B]) LinkLocalIPv6() [16]byte {
	return LinkLocalAddr(n.link.ExtendedAddr())
}

// MeshLocalRLOCIPv6 returns the node's mesh-local RLOC IPv6 address.
func (n *Node[LinkT, B]) MeshLocalRLOCIPv6() [16]byte {
	return MeshLocalRLOCAddr(n.netCfg.MeshLocalPrefix, n.netCfg.RLOC16)
}

// SendUDP compresses an IPv6/UDP datagram via RFC 6282 6LoWPAN IPHC/NHC-UDP,
// fragments it via RFC 4944 if > 96 bytes, and transmits it over IEEE 802.15.4.
func (n *Node[LinkT, B]) SendUDP(dgram UDPDatagram, dstShort uint16, dstExt *[8]byte) error {
	n.mu.Lock()
	defer n.mu.Unlock()

	srcExt := n.link.ExtendedAddr()
	srcShort := n.link.ShortAddr()

	var comp [MaxIPv6DatagramSize + 64]byte
	var dstShortPtr *uint16
	if dstExt == nil && dstShort != ieee802154.BroadcastShortAddr {
		dstShortPtr = &dstShort
	}
	compLen, err := Compress6LoWPANUDP(&dgram, n.netCfg.MeshLocalPrefix, &srcExt, &srcShort, dstExt, dstShortPtr, comp[:])
	if err != nil {
		return err
	}

	n.fragTag++
	frags, err := Fragment6LoWPAN(comp[:compLen], n.fragTag, MaxSingleFrame6Lo)
	if err != nil {
		return err
	}

	pan := n.link.PANID()
	for _, frag := range frags {
		var f ieee802154.Frame
		f.Type = ieee802154.FrameData
		f.Version = 1
		f.PANIDCompression = true
		f.Seq = n.link.NextSeq()
		f.DstPANID = pan
		f.SrcPANID = pan
		if dstExt != nil {
			f.DstMode = ieee802154.AddrExtended
			f.DstExt = *dstExt
			f.AckRequest = true
		} else {
			f.DstMode = ieee802154.AddrShort
			f.DstShort = dstShort
			f.AckRequest = dstShort != ieee802154.BroadcastShortAddr
		}
		if isLinkLocal64(dgram.SrcIP) || srcShort == ieee802154.UnassignedShort {
			f.SrcMode = ieee802154.AddrExtended
			f.SrcExt = srcExt
		} else {
			f.SrcMode = ieee802154.AddrShort
			f.SrcShort = srcShort
		}
		f.Payload = frag

		if err := n.link.TransmitFrame(&f); err != nil {
			return err
		}
	}
	return nil
}

// ReceiveUDP waits up to timeout for a complete (possibly multi-fragment) 6LoWPAN
// IPv6/UDP datagram from the underlying IEEE 802.15.4 link.
func (n *Node[LinkT, B]) ReceiveUDP(timeout time.Duration) (UDPDatagram, error) {
	var out UDPDatagram
	deadline := time.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return out, ieee802154.ErrTimeout
		}
		f, err := n.link.ReceiveFrame(rem)
		if err != nil {
			return out, err
		}
		if f.Type != ieee802154.FrameData || len(f.Payload) == 0 {
			continue
		}

		n.mu.Lock()
		full, rErr := n.reasm.Push(f.Payload)
		pfx := n.netCfg.MeshLocalPrefix
		n.mu.Unlock()

		if rErr == ErrIncompleteFrag {
			continue
		}
		if rErr != nil {
			return out, rErr
		}

		var srcExtPtr, dstExtPtr *[8]byte
		var srcShortPtr, dstShortPtr *uint16
		if f.SrcMode == ieee802154.AddrExtended {
			ext := f.SrcExt
			srcExtPtr = &ext
		} else if f.SrcMode == ieee802154.AddrShort {
			sh := f.SrcShort
			srcShortPtr = &sh
		}
		if f.DstMode == ieee802154.AddrExtended {
			ext := f.DstExt
			dstExtPtr = &ext
		} else if f.DstMode == ieee802154.AddrShort {
			sh := f.DstShort
			dstShortPtr = &sh
		}

		dgram, err := Decompress6LoWPANUDP(full, pfx, srcExtPtr, srcShortPtr, dstExtPtr, dstShortPtr)
		if err != nil {
			return out, err
		}
		return dgram, nil
	}
}

// SendMLEAdvertisement broadcasts an AES-CCM*-authenticated Thread MLE Advertisement
// (Source Address RLOC16 + Leader Data + Version TLVs) to ff02::1:19788.
func (n *Node[LinkT, B]) SendMLEAdvertisement() error {
	n.mu.Lock()
	fc := n.mleFrameCtr
	n.mleFrameCtr++
	rloc := n.netCfg.RLOC16
	partID := n.netCfg.PartitionID
	keySeq := n.netCfg.KeySequence
	mleKey := n.mleKey
	n.mu.Unlock()

	var rlocBytes [2]byte
	binary.BigEndian.PutUint16(rlocBytes[:], rloc)
	var verBytes [2]byte
	binary.BigEndian.PutUint16(verBytes[:], ThreadProtocolVersion)

	msg := MLEMessage{
		Command:      MLECmdAdvertisement,
		KeySequence:  keySeq,
		FrameCounter: fc,
		TLVs: []TLV{
			{Type: TLVSourceAddress, Value: rlocBytes[:]},
			EncodeLeaderDataTLV(LeaderData{
				PartitionID:       partID,
				Weighting:         64,
				DataVersion:       1,
				StableDataVersion: 1,
				LeaderRouterID:    uint8(rloc >> 10),
			}),
			{Type: TLVVersion, Value: verBytes[:]},
		},
	}

	srcIP := n.LinkLocalIPv6()
	dstIP := LinkLocalAllNodes
	var mleWire [128]byte
	mLen, err := EncodeMLEMessage(n.block, &msg, mleKey, srcIP, dstIP, mleWire[:])
	if err != nil {
		return err
	}

	return n.SendUDP(UDPDatagram{
		SrcIP:    srcIP,
		DstIP:    dstIP,
		HopLimit: 255,
		SrcPort:  MLEUDPPort,
		DstPort:  MLEUDPPort,
		Payload:  mleWire[:mLen],
	}, ieee802154.BroadcastShortAddr, nil)
}

// DecodeMLE extracts and authenticates an MLE message from a received UDPDatagram.
func (n *Node[LinkT, B]) DecodeMLE(dgram UDPDatagram) (MLEMessage, error) {
	n.mu.Lock()
	key := n.mleKey
	n.mu.Unlock()
	return DecodeMLEMessage(n.block, dgram.Payload, key, dgram.SrcIP, dgram.DstIP)
}
