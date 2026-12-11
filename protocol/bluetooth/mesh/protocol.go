// Package mesh implements a portable Bluetooth Mesh Profile 1.0/1.1 protocol
// stack over any advertising Bearer. AES runs on the aes.Block given to
// NewNode and to the toolbox functions, so a hardware engine (for example the
// nRF52840 ECB) is selected by type.
//
// Supported layers:
//   - Cryptographic toolbox: s1, k1, k2 (NID/EncryptionKey/PrivacyKey), k3
//     (64-bit NetworkID), k4 (6-bit AID), and BeaconKey derivation
//   - Network layer: Network PDU encryption/decryption, PECB header obfuscation,
//     Replay Protection List (RPL), duplicate message cache, and managed-flooding relay
//   - Lower & Upper Transport layers: Unsegmented and Segmented Access messages
//     (up to 32 segments / 380-byte Access payloads) with AppKey and DevKey AES-CCM
//   - Access layer: 1/2/3-byte model opcodes, Foundation & Generic OnOff helpers
//   - Beacons & Provisioning: Secure Network Beacon (AD 0x2B) and PB-ADV (AD 0x29)
package mesh

import (
	"encoding/binary"
	"errors"
	"sync"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// Bluetooth Mesh Advertising Data (AD) types.
const (
	ADTypePBAdv       uint8 = 0x29
	ADTypeMeshMessage uint8 = 0x2A
	ADTypeMeshBeacon  uint8 = 0x2B

	BeaconTypeUnprovisioned uint8 = 0x00
	BeaconTypeSecureNetwork uint8 = 0x01

	MaxNetworkPDULen     = 29
	MaxUnsegAccessLen    = 11 // 15-byte Upper Transport - 4-byte TransMIC
	MaxSegAccessLen      = 380
	MaxSegmentsPerMsg    = 32
	SegAccessChunkLen    = 12
	DefaultTTL           = 7
	ReplayListCapacity   = 32
	MessageCacheCapacity = 32
)

// Standard Bluetooth Mesh addresses and Foundation / Generic Model opcodes.
const (
	AddrUnassigned uint16 = 0x0000
	AddrAllProxies uint16 = 0xFFFC
	AddrAllFriends uint16 = 0xFFFD
	AddrAllRelays  uint16 = 0xFFFE
	AddrAllNodes   uint16 = 0xFFFF

	OpcodeConfigCompositionDataGet uint32 = 0x8008
	OpcodeConfigAppKeyAdd          uint32 = 0x00
	OpcodeConfigModelAppBind       uint32 = 0x803D

	OpcodeGenericOnOffGet      uint32 = 0x8201
	OpcodeGenericOnOffSet      uint32 = 0x8202
	OpcodeGenericOnOffSetUnack uint32 = 0x8203
	OpcodeGenericOnOffStatus   uint32 = 0x8204
)

var (
	ErrInvalidPDU    = errors.New("mesh: malformed PDU")
	ErrNIDMismatch   = errors.New("mesh: unknown network ID (NID)")
	ErrAIDMismatch   = errors.New("mesh: unknown application key ID (AID)")
	ErrMICMismatch   = errors.New("mesh: MIC authentication failed")
	ErrReplay        = errors.New("mesh: replayed sequence number")
	ErrDuplicate     = errors.New("mesh: duplicate cached PDU")
	ErrUnprovisioned = errors.New("mesh: node is not provisioned")
	ErrPayloadTooBig = errors.New("mesh: access payload exceeds maximum length")
	ErrIncompleteSeg = errors.New("mesh: awaiting remaining transport segments")
)

// AddressType classifies a 16-bit Bluetooth Mesh address.
type AddressType uint8

const (
	AddressUnassigned AddressType = iota
	AddressUnicast
	AddressVirtual
	AddressGroup
)

// ClassifyAddress returns the Bluetooth Mesh address type of addr.
func ClassifyAddress(addr uint16) AddressType {
	switch {
	case addr == 0x0000:
		return AddressUnassigned
	case addr&0x8000 == 0:
		return AddressUnicast
	case addr&0xC000 == 0x8000:
		return AddressVirtual
	default:
		return AddressGroup
	}
}

// NetworkKeys holds all derived cryptographic material for a 128-bit NetKey.
type NetworkKeys struct {
	NetKey        [16]byte
	NID           uint8 // 7-bit Network Identifier
	EncryptionKey [16]byte
	PrivacyKey    [16]byte
	NetworkID     [8]byte // 64-bit public Network ID (k3)
	BeaconKey     [16]byte
}

// AppKeyEntry holds a 128-bit AppKey and its derived 6-bit AID.
type AppKeyEntry struct {
	AppKey [16]byte
	AID    uint8
	Valid  bool
}

// S1 implements the Bluetooth Mesh s1(M) salt generation function.
func S1[B aes.Block](b B, m []byte) ([16]byte, error) {
	var zero [16]byte
	return aes.CMAC(b, zero, m)
}

// K1 implements the Bluetooth Mesh k1(N, SALT, P) key derivation function.
func K1[B aes.Block](b B, n []byte, salt [16]byte, p []byte) ([16]byte, error) {
	t, err := aes.CMAC(b, salt, n)
	if err != nil {
		return [16]byte{}, err
	}
	return aes.CMAC(b, t, p)
}

// K2 implements the Bluetooth Mesh k2(N, P) network key material derivation
// function, returning 7-bit NID, 128-bit EncryptionKey, and 128-bit PrivacyKey.
func K2[B aes.Block](b B, n [16]byte, p []byte) (nid uint8, encKey [16]byte, privKey [16]byte, err error) {
	salt, err := S1(b, []byte("smk2"))
	if err != nil {
		return 0, encKey, privKey, err
	}
	t, err := aes.CMAC(b, salt, n[:])
	if err != nil {
		return 0, encKey, privKey, err
	}

	var buf [64]byte
	// T1 = AES-CMAC_T(T0 || P || 0x01), where T0 is empty.
	if 16+len(p)+1 > len(buf) {
		return 0, encKey, privKey, ErrInvalidPDU
	}
	n1 := copy(buf[:], p)
	buf[n1] = 0x01
	t1, err := aes.CMAC(b, t, buf[:n1+1])
	if err != nil {
		return 0, encKey, privKey, err
	}

	// T2 = AES-CMAC_T(T1 || P || 0x02)
	copy(buf[:16], t1[:])
	n2 := 16 + copy(buf[16:], p)
	buf[n2] = 0x02
	t2, err := aes.CMAC(b, t, buf[:n2+1])
	if err != nil {
		return 0, encKey, privKey, err
	}

	// T3 = AES-CMAC_T(T2 || P || 0x03)
	copy(buf[:16], t2[:])
	n3 := 16 + copy(buf[16:], p)
	buf[n3] = 0x03
	t3, err := aes.CMAC(b, t, buf[:n3+1])
	if err != nil {
		return 0, encKey, privKey, err
	}

	return t1[15] & 0x7F, t2, t3, nil
}

// K3 implements the Bluetooth Mesh k3(N) 64-bit Network ID derivation function.
func K3[B aes.Block](b B, n [16]byte) ([8]byte, error) {
	var out [8]byte
	salt, err := S1(b, []byte("smk3"))
	if err != nil {
		return out, err
	}
	t, err := aes.CMAC(b, salt, n[:])
	if err != nil {
		return out, err
	}
	full, err := aes.CMAC(b, t, []byte{'i', 'd', '6', '4', 0x01})
	if err != nil {
		return out, err
	}
	copy(out[:], full[8:16])
	return out, nil
}

// K4 implements the Bluetooth Mesh k4(N) 6-bit Application Key Identifier (AID) derivation.
func K4[B aes.Block](b B, n [16]byte) (uint8, error) {
	salt, err := S1(b, []byte("smk4"))
	if err != nil {
		return 0, err
	}
	t, err := aes.CMAC(b, salt, n[:])
	if err != nil {
		return 0, err
	}
	full, err := aes.CMAC(b, t, []byte{'i', 'd', '6', 0x01})
	if err != nil {
		return 0, err
	}
	return full[15] & 0x3F, nil
}

// DeriveNetworkKeys derives all master flooding credentials (NID, EncryptionKey,
// PrivacyKey, NetworkID, and BeaconKey) from a 128-bit NetKey.
func DeriveNetworkKeys[B aes.Block](b B, netKey [16]byte) (NetworkKeys, error) {
	var nk NetworkKeys
	nk.NetKey = netKey
	nid, enc, priv, err := K2(b, netKey, []byte{0x00})
	if err != nil {
		return nk, err
	}
	netID, err := K3(b, netKey)
	if err != nil {
		return nk, err
	}
	nkbk, err := S1(b, []byte("nkbk"))
	if err != nil {
		return nk, err
	}
	beaconKey, err := K1(b, netKey[:], nkbk, []byte{'i', 'd', '1', '2', '8', 0x01})
	if err != nil {
		return nk, err
	}
	nk.NID = nid
	nk.EncryptionKey = enc
	nk.PrivacyKey = priv
	nk.NetworkID = netID
	nk.BeaconKey = beaconKey
	return nk, nil
}

// NetworkPDU represents a decoded Bluetooth Mesh Network Layer PDU.
type NetworkPDU struct {
	IVI          uint8
	NID          uint8
	CTL          bool
	TTL          uint8
	Seq          uint32 // 24-bit sequence number
	Src          uint16
	Dst          uint16
	TransportPDU [16]byte
	TransportLen uint8
}

func buildNetworkNonce(ctl bool, ttl uint8, seq uint32, src uint16, ivIndex uint32) [13]byte {
	var nonce [13]byte
	nonce[0] = 0x00
	nonce[1] = ttl & 0x7F
	if ctl {
		nonce[1] |= 0x80
	}
	nonce[2] = byte(seq >> 16)
	nonce[3] = byte(seq >> 8)
	nonce[4] = byte(seq)
	binary.BigEndian.PutUint16(nonce[5:7], src)
	// nonce[7..8] = 0x0000 Pad
	binary.BigEndian.PutUint32(nonce[9:13], ivIndex)
	return nonce
}

func buildAppOrDevNonce(devKey bool, aszmic bool, seq uint32, src, dst uint16, ivIndex uint32) [13]byte {
	var nonce [13]byte
	if devKey {
		nonce[0] = 0x02
	} else {
		nonce[0] = 0x01
	}
	if aszmic {
		nonce[1] = 0x80
	}
	nonce[2] = byte(seq >> 16)
	nonce[3] = byte(seq >> 8)
	nonce[4] = byte(seq)
	binary.BigEndian.PutUint16(nonce[5:7], src)
	binary.BigEndian.PutUint16(nonce[7:9], dst)
	binary.BigEndian.PutUint32(nonce[9:13], ivIndex)
	return nonce
}

// EncryptNetworkPDU encrypts and obfuscates pdu into dst (capacity >= 29 bytes),
// returning the wire-ready Network PDU bytes.
func EncryptNetworkPDU[B aes.Block](b B, keys *NetworkKeys, ivIndex uint32, pdu *NetworkPDU, dst []byte) ([]byte, error) {
	micSize := 4
	maxTrans := 16
	if pdu.CTL {
		micSize = 8
		maxTrans = 12
	}
	if pdu.TransportLen < 1 || int(pdu.TransportLen) > maxTrans {
		return nil, ErrInvalidPDU
	}
	wireLen := 1 + 6 + 2 + int(pdu.TransportLen) + micSize
	if len(dst) < wireLen {
		return nil, ErrInvalidPDU
	}

	var plain [18]byte
	binary.BigEndian.PutUint16(plain[0:2], pdu.Dst)
	copy(plain[2:2+pdu.TransportLen], pdu.TransportPDU[:pdu.TransportLen])
	plainLen := 2 + int(pdu.TransportLen)

	nonce := buildNetworkNonce(pdu.CTL, pdu.TTL, pdu.Seq, pdu.Src, ivIndex)
	encOut, err := aes.CCMSeal(b, keys.EncryptionKey, nonce[:], nil, plain[:plainLen], micSize, dst[7:wireLen])
	if err != nil {
		return nil, err
	}

	// PECB = AES-ECB(PrivacyKey, 0x0000000000 || IVIndex || PrivacyRandom[0..6])
	var pecbIn [16]byte
	binary.BigEndian.PutUint32(pecbIn[5:9], ivIndex)
	copy(pecbIn[9:16], encOut[:7])
	pecb, err := b.EncryptBlock(keys.PrivacyKey, pecbIn)
	if err != nil {
		return nil, err
	}

	var hdr [6]byte
	hdr[0] = pdu.TTL & 0x7F
	if pdu.CTL {
		hdr[0] |= 0x80
	}
	hdr[1] = byte(pdu.Seq >> 16)
	hdr[2] = byte(pdu.Seq >> 8)
	hdr[3] = byte(pdu.Seq)
	binary.BigEndian.PutUint16(hdr[4:6], pdu.Src)

	dst[0] = (byte(ivIndex&1) << 7) | (keys.NID & 0x7F)
	for i := 0; i < 6; i++ {
		dst[1+i] = hdr[i] ^ pecb[i]
	}
	return dst[:wireLen], nil
}

// DecryptNetworkPDU de-obfuscates and authenticates a wire Network PDU using keys
// and the node's current ivIndex (automatically selecting ivIndex-1 if IVI differs).
func DecryptNetworkPDU[B aes.Block](b B, keys *NetworkKeys, currentIVIndex uint32, raw []byte, out *NetworkPDU) (usedIV uint32, err error) {
	if len(raw) < 14 || len(raw) > MaxNetworkPDULen {
		return 0, ErrInvalidPDU
	}
	ivi := (raw[0] >> 7) & 1
	nid := raw[0] & 0x7F
	if nid != (keys.NID & 0x7F) {
		return 0, ErrNIDMismatch
	}

	usedIV = currentIVIndex
	if uint8(currentIVIndex&1) != ivi && currentIVIndex > 0 {
		usedIV = currentIVIndex - 1
	}

	var pecbIn [16]byte
	binary.BigEndian.PutUint32(pecbIn[5:9], usedIV)
	copy(pecbIn[9:16], raw[7:14])
	pecb, err := b.EncryptBlock(keys.PrivacyKey, pecbIn)
	if err != nil {
		return 0, err
	}

	var hdr [6]byte
	for i := 0; i < 6; i++ {
		hdr[i] = raw[1+i] ^ pecb[i]
	}
	ctl := (hdr[0] & 0x80) != 0
	ttl := hdr[0] & 0x7F
	seq := uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3])
	src := binary.BigEndian.Uint16(hdr[4:6])

	micSize := 4
	if ctl {
		micSize = 8
	}
	encPart := raw[7:]
	if len(encPart) < 2+1+micSize {
		return 0, ErrInvalidPDU
	}

	nonce := buildNetworkNonce(ctl, ttl, seq, src, usedIV)
	var plain [18]byte
	dec, err := meshCCMOpen(b, keys.EncryptionKey, nonce[:], nil, encPart, micSize, plain[:])
	if err != nil {
		return 0, err
	}

	out.IVI = ivi
	out.NID = nid
	out.CTL = ctl
	out.TTL = ttl
	out.Seq = seq
	out.Src = src
	out.Dst = binary.BigEndian.Uint16(dec[0:2])
	tLen := len(dec) - 2
	copy(out.TransportPDU[:], dec[2:2+tLen])
	out.TransportLen = uint8(tLen)
	return usedIV, nil
}

// EncodeOpcode encodes a 1-, 2-, or 3-byte Bluetooth Mesh Access Layer opcode
// into dst (capacity >= 3), returning the number of bytes written.
func EncodeOpcode(opcode uint32, dst []byte) (int, error) {
	switch {
	case opcode <= 0x7E:
		if len(dst) < 1 {
			return 0, ErrInvalidPDU
		}
		dst[0] = byte(opcode)
		return 1, nil
	case opcode >= 0x8000 && opcode <= 0xBFFF:
		if len(dst) < 2 {
			return 0, ErrInvalidPDU
		}
		binary.BigEndian.PutUint16(dst[:2], uint16(opcode))
		return 2, nil
	case opcode >= 0xC00000 && opcode <= 0xFFFFFF:
		if len(dst) < 3 {
			return 0, ErrInvalidPDU
		}
		dst[0] = byte(opcode >> 16)
		dst[1] = byte(opcode >> 8)
		dst[2] = byte(opcode)
		return 3, nil
	default:
		return 0, ErrInvalidPDU
	}
}

// DecodeOpcode decodes a 1-, 2-, or 3-byte Access Layer opcode from accessPayload,
// returning the opcode, its parameter slice, and nil/ErrInvalidPDU.
func DecodeOpcode(accessPayload []byte) (opcode uint32, params []byte, err error) {
	if len(accessPayload) == 0 {
		return 0, nil, ErrInvalidPDU
	}
	b0 := accessPayload[0]
	if b0 == 0x7F {
		return 0, nil, ErrInvalidPDU // RFU
	}
	switch {
	case b0&0x80 == 0:
		return uint32(b0), accessPayload[1:], nil
	case b0&0xC0 == 0x80:
		if len(accessPayload) < 2 {
			return 0, nil, ErrInvalidPDU
		}
		return uint32(binary.BigEndian.Uint16(accessPayload[:2])), accessPayload[2:], nil
	default:
		if len(accessPayload) < 3 {
			return 0, nil, ErrInvalidPDU
		}
		op := uint32(accessPayload[0])<<16 | uint32(accessPayload[1])<<8 | uint32(accessPayload[2])
		return op, accessPayload[3:], nil
	}
}

// BuildSecureNetworkBeacon formats a 22-byte Secure Network Beacon payload
// (suitable for ADTypeMeshBeacon 0x2B): 0x01 || Flags || NetworkID(8) || IVIndex(4) || CMAC(8).
func BuildSecureNetworkBeacon[B aes.Block](b B, keys *NetworkKeys, keyRefresh, ivUpdate bool, ivIndex uint32, dst []byte) ([]byte, error) {
	if len(dst) < 22 {
		return nil, ErrInvalidPDU
	}
	var flags byte
	if keyRefresh {
		flags |= 0x01
	}
	if ivUpdate {
		flags |= 0x02
	}
	dst[0] = BeaconTypeSecureNetwork
	dst[1] = flags
	copy(dst[2:10], keys.NetworkID[:])
	binary.BigEndian.PutUint32(dst[10:14], ivIndex)

	mac, err := aes.CMAC(b, keys.BeaconKey, dst[1:14])
	if err != nil {
		return nil, err
	}
	copy(dst[14:22], mac[:8])
	return dst[:22], nil
}

// VerifySecureNetworkBeacon authenticates a 22-byte Secure Network Beacon payload.
func VerifySecureNetworkBeacon[B aes.Block](b B, keys *NetworkKeys, beacon []byte) (ivIndex uint32, keyRefresh, ivUpdate bool, err error) {
	if len(beacon) != 22 || beacon[0] != BeaconTypeSecureNetwork {
		return 0, false, false, ErrInvalidPDU
	}
	for i := 0; i < 8; i++ {
		if beacon[2+i] != keys.NetworkID[i] {
			return 0, false, false, ErrNIDMismatch
		}
	}
	mac, err := aes.CMAC(b, keys.BeaconKey, beacon[1:14])
	if err != nil {
		return 0, false, false, err
	}
	var diff byte
	for i := 0; i < 8; i++ {
		diff |= mac[i] ^ beacon[14+i]
	}
	if diff != 0 {
		return 0, false, false, ErrMICMismatch
	}
	flags := beacon[1]
	return binary.BigEndian.Uint32(beacon[10:14]), (flags & 0x01) != 0, (flags & 0x02) != 0, nil
}

// PBAdvFCS computes the 3GPP TS 27.010 CRC-8 FCS (polynomial x^8 + x^2 + x + 1)
// used by Bluetooth Mesh PB-ADV Generic Provisioning Transaction Start PDUs.
func PBAdvFCS(data []byte) uint8 {
	crc := uint8(0xFF)
	for _, b := range data {
		crc ^= b
		for bit := 0; bit < 8; bit++ {
			if crc&0x80 != 0 {
				crc = (crc << 1) ^ 0x07
			} else {
				crc <<= 1
			}
		}
	}
	return ^crc
}

// BuildPBAdvTransactionStart formats a PB-ADV AD payload (LinkID || TxNum ||
// SegN|0x00 || TotalLen(2) || FCS || FirstChunk) into dst.
func BuildPBAdvTransactionStart(linkID uint32, txNum uint8, provPDU []byte, dst []byte) ([]byte, error) {
	if len(provPDU) == 0 || len(provPDU) > 64 {
		return nil, ErrInvalidPDU
	}
	chunk := len(provPDU)
	segN := uint8(0)
	if chunk > 20 {
		rem := len(provPDU) - 20
		segN = uint8((rem + 22) / 23)
		chunk = 20
	}
	if len(dst) < 5+4+chunk {
		return nil, ErrInvalidPDU
	}
	binary.BigEndian.PutUint32(dst[0:4], linkID)
	dst[4] = txNum
	dst[5] = (segN << 2) | 0x00 // GPCF = 0b00 (Transaction Start)
	binary.BigEndian.PutUint16(dst[6:8], uint16(len(provPDU)))
	dst[8] = PBAdvFCS(provPDU)
	copy(dst[9:9+chunk], provPDU[:chunk])
	return dst[:9+chunk], nil
}

// AccessMessage represents a decrypted Bluetooth Mesh Access Layer message.
type AccessMessage struct {
	Src     uint16
	Dst     uint16
	TTL     uint8
	Seq     uint32
	Opcode  uint32
	Params  []byte
	UsedDev bool
	AppIdx  int
}

// Bearer transmits and scans Bluetooth Mesh Advertising Data frames (ADType 0x29/0x2A/0x2B).
type Bearer interface {
	SendAD(adType uint8, payload []byte) error
}

// NoopBearer is a zero-cost Bearer implementation that discards outgoing frames
// (useful for receive-only or pure codec nodes without interface dispatch).
type NoopBearer struct{}

func (NoopBearer) SendAD(uint8, []byte) error { return nil }

type rplEntry struct {
	src     uint16
	ivIndex uint32
	lastSeq uint32
	valid   bool
}

type segReassembly struct {
	active   bool
	src      uint16
	dst      uint16
	akf      bool
	aid      uint8
	szmic    bool
	seqZero  uint16
	seqAuth  uint32
	ivIndex  uint32
	segN     uint8
	gotMask  uint32
	ttl      uint8
	buf      [MaxSegmentsPerMsg * SegAccessChunkLen]byte
	totalLen int
}

// Node manages a provisioned Bluetooth Mesh node's keys, sequence number,
// replay protection, managed-flooding relay, and Access Layer dispatch over a
// generic BearerT without interface call dispatch.
type Node[BearerT Bearer, B aes.Block] struct {
	mu          sync.Mutex
	provisioned bool
	unicastAddr uint16
	ivIndex     uint32
	seq         uint32
	defaultTTL  uint8
	relayEnable bool

	netKeys NetworkKeys
	devKey  [16]byte
	appKeys [4]AppKeyEntry
	subList [8]uint16

	rpl      [ReplayListCapacity]rplEntry
	rplClock int

	cache      [MessageCacheCapacity][16]byte
	cacheLen   [MessageCacheCapacity]uint8
	cacheClock int

	reasm [2]segReassembly

	bearer   BearerT
	block    B
	onAccess func(msg AccessMessage)
}

// NewNode constructs a Bluetooth Mesh node attached to bearer that runs its
// AES operations on block.
func NewNode[BearerT Bearer, B aes.Block](bearer BearerT, block B) *Node[BearerT, B] {
	return &Node[BearerT, B]{
		defaultTTL:  DefaultTTL,
		relayEnable: true,
		bearer:      bearer,
		block:       block,
	}
}

// meshCCMOpen is aes.CCMOpen with the authentication error reported as
// ErrMICMismatch.
func meshCCMOpen[B aes.Block](b B, key [16]byte, nonce, aad, ciphertext []byte, tagSize int, dst []byte) ([]byte, error) {
	out, err := aes.CCMOpen(b, key, nonce, aad, ciphertext, tagSize, dst)
	if err == aes.ErrAuthFailed {
		return nil, ErrMICMismatch
	}
	return out, err
}

// Provision configures the node's primary NetKey, DevKey, IV Index, and unicast element address.
func (n *Node[BearerT, B]) Provision(netKey, devKey [16]byte, ivIndex uint32, unicastAddr uint16) error {
	if ClassifyAddress(unicastAddr) != AddressUnicast {
		return ErrInvalidPDU
	}
	nk, err := DeriveNetworkKeys(n.block, netKey)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.netKeys = nk
	n.devKey = devKey
	n.ivIndex = ivIndex
	n.unicastAddr = unicastAddr
	n.seq = 0
	n.provisioned = true
	return nil
}

// AddAppKey installs an Application Key in slot idx (0..3).
func (n *Node[BearerT, B]) AddAppKey(idx int, appKey [16]byte) error {
	if idx < 0 || idx >= len(n.appKeys) {
		return ErrInvalidPDU
	}
	aid, err := K4(n.block, appKey)
	if err != nil {
		return err
	}
	n.mu.Lock()
	n.appKeys[idx] = AppKeyEntry{AppKey: appKey, AID: aid, Valid: true}
	n.mu.Unlock()
	return nil
}

// Subscribe adds a group address (0xC000..0xFFFE) to the node's subscription list.
func (n *Node[BearerT, B]) Subscribe(groupAddr uint16) error {
	if ClassifyAddress(groupAddr) != AddressGroup {
		return ErrInvalidPDU
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for i := range n.subList {
		if n.subList[i] == groupAddr || n.subList[i] == 0 {
			n.subList[i] = groupAddr
			return nil
		}
	}
	n.subList[0] = groupAddr
	return nil
}

// SetRelayEnabled enables or disables managed-flooding relay of multi-hop PDUs.
func (n *Node[BearerT, B]) SetRelayEnabled(enabled bool) {
	n.mu.Lock()
	n.relayEnable = enabled
	n.mu.Unlock()
}

// SetAccessHandler registers the callback invoked when an authenticated Access
// message addressed to this node (or a subscribed group / 0xFFFF) arrives.
func (n *Node[BearerT, B]) SetAccessHandler(fn func(msg AccessMessage)) {
	n.mu.Lock()
	n.onAccess = fn
	n.mu.Unlock()
}

// NetworkKeys returns a copy of the node's derived primary network keys.
func (n *Node[BearerT, B]) NetworkKeys() NetworkKeys {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.netKeys
}

// PackAccessPDUs encrypts an Access Layer message (opcode + params) and packs it
// into one or more wire Network PDUs (automatically segmenting payloads > 11 bytes).
func (n *Node[BearerT, B]) PackAccessPDUs(appIdx int, useDevKey bool, dst uint16, ttl uint8, opcode uint32, params []byte, outPDUs [][MaxNetworkPDULen]byte, outLens []uint8) (count int, err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.provisioned {
		return 0, ErrUnprovisioned
	}

	var key [16]byte
	var aid uint8
	akf := !useDevKey
	if useDevKey {
		key = n.devKey
	} else {
		if appIdx < 0 || appIdx >= len(n.appKeys) || !n.appKeys[appIdx].Valid {
			return 0, ErrAIDMismatch
		}
		key = n.appKeys[appIdx].AppKey
		aid = n.appKeys[appIdx].AID
	}

	var accessBuf [MaxSegAccessLen]byte
	opLen, err := EncodeOpcode(opcode, accessBuf[:3])
	if err != nil {
		return 0, err
	}
	if opLen+len(params) > MaxSegAccessLen {
		return 0, ErrPayloadTooBig
	}
	copy(accessBuf[opLen:], params)
	accessLen := opLen + len(params)

	if ttl == 0xFF {
		ttl = n.defaultTTL
	}

	// Unsegmented Access message if accessLen <= 11 bytes.
	if accessLen <= MaxUnsegAccessLen {
		if len(outPDUs) < 1 || len(outLens) < 1 {
			return 0, ErrPayloadTooBig
		}
		seq := n.seq
		n.seq++

		nonce := buildAppOrDevNonce(useDevKey, false, seq, n.unicastAddr, dst, n.ivIndex)
		var upper [15]byte
		encUpper, err := aes.CCMSeal(n.block, key, nonce[:], nil, accessBuf[:accessLen], 4, upper[:])
		if err != nil {
			return 0, err
		}

		var netPDU NetworkPDU
		netPDU.CTL = false
		netPDU.TTL = ttl
		netPDU.Seq = seq
		netPDU.Src = n.unicastAddr
		netPDU.Dst = dst
		hdr0 := aid & 0x3F
		if akf {
			hdr0 |= 0x40
		}
		netPDU.TransportPDU[0] = hdr0 // SEG=0
		copy(netPDU.TransportPDU[1:], encUpper)
		netPDU.TransportLen = uint8(1 + len(encUpper))

		wire, err := EncryptNetworkPDU(n.block, &n.netKeys, n.ivIndex, &netPDU, outPDUs[0][:])
		if err != nil {
			return 0, err
		}
		outLens[0] = uint8(len(wire))
		return 1, nil
	}

	// Segmented Access message (4-byte TransMIC, SZMIC=0).
	totalUpperLen := accessLen + 4
	numSegs := (totalUpperLen + SegAccessChunkLen - 1) / SegAccessChunkLen
	if numSegs > MaxSegmentsPerMsg || len(outPDUs) < numSegs || len(outLens) < numSegs {
		return 0, ErrPayloadTooBig
	}

	seqAuth := n.seq
	seqZero := uint16(seqAuth & 0x1FFF)
	nonce := buildAppOrDevNonce(useDevKey, false, seqAuth, n.unicastAddr, dst, n.ivIndex)
	var upper [MaxSegAccessLen + 4]byte
	encUpper, err := aes.CCMSeal(n.block, key, nonce[:], nil, accessBuf[:accessLen], 4, upper[:])
	if err != nil {
		return 0, err
	}

	segN := uint8(numSegs - 1)
	for segO := 0; segO < numSegs; segO++ {
		seq := n.seq
		n.seq++

		var netPDU NetworkPDU
		netPDU.CTL = false
		netPDU.TTL = ttl
		netPDU.Seq = seq
		netPDU.Src = n.unicastAddr
		netPDU.Dst = dst

		hdr0 := byte(0x80) | (aid & 0x3F) // SEG=1
		if akf {
			hdr0 |= 0x40
		}
		// 24-bit segment header: SZMIC(1)=0 | SeqZero(13) | SegO(5) | SegN(5)
		segHdr := (uint32(seqZero&0x1FFF) << 10) | (uint32(segO&0x1F) << 5) | uint32(segN&0x1F)
		netPDU.TransportPDU[0] = hdr0
		netPDU.TransportPDU[1] = byte(segHdr >> 16)
		netPDU.TransportPDU[2] = byte(segHdr >> 8)
		netPDU.TransportPDU[3] = byte(segHdr)

		off := segO * SegAccessChunkLen
		chunk := len(encUpper) - off
		if chunk > SegAccessChunkLen {
			chunk = SegAccessChunkLen
		}
		copy(netPDU.TransportPDU[4:4+chunk], encUpper[off:off+chunk])
		netPDU.TransportLen = uint8(4 + chunk)

		wire, err := EncryptNetworkPDU(n.block, &n.netKeys, n.ivIndex, &netPDU, outPDUs[segO][:])
		if err != nil {
			return 0, err
		}
		outLens[segO] = uint8(len(wire))
	}
	return numSegs, nil
}

// PublishAccess encrypts and transmits an Access Layer message over the configured Bearer.
func (n *Node[BearerT, B]) PublishAccess(appIdx int, dst uint16, opcode uint32, params []byte) error {
	return n.sendAccess(appIdx, false, dst, 0xFF, opcode, params)
}

// sendAccess packs an access message with the AppKey at appIdx (or the
// DevKey) and transmits every resulting network PDU on the bearer.
func (n *Node[BearerT, B]) sendAccess(appIdx int, useDevKey bool, dst uint16, ttl uint8, opcode uint32, params []byte) error {
	var pdus [MaxSegmentsPerMsg][MaxNetworkPDULen]byte
	var lens [MaxSegmentsPerMsg]uint8
	cnt, err := n.PackAccessPDUs(appIdx, useDevKey, dst, ttl, opcode, params, pdus[:], lens[:])
	if err != nil {
		return err
	}
	for i := 0; i < cnt; i++ {
		if err := n.bearer.SendAD(ADTypeMeshMessage, pdus[i][:lens[i]]); err != nil {
			return err
		}
	}
	return nil
}

// SendGenericOnOff publishes a Bluetooth Mesh Generic OnOff Set (or Set Unacknowledged) message.
func (n *Node[BearerT, B]) SendGenericOnOff(appIdx int, dst uint16, on bool, tid uint8, acked bool) error {
	var state byte
	if on {
		state = 1
	}
	op := OpcodeGenericOnOffSetUnack
	if acked {
		op = OpcodeGenericOnOffSet
	}
	return n.PublishAccess(appIdx, dst, op, []byte{state, tid})
}

func (n *Node[BearerT, B]) isDuplicateLocked(raw []byte) bool {
	keyLen := len(raw)
	if keyLen > 16 {
		keyLen = 16
	}
	for i := range n.cache {
		if int(n.cacheLen[i]) == keyLen {
			match := true
			for j := 0; j < keyLen; j++ {
				if n.cache[i][j] != raw[j] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	slot := n.cacheClock
	n.cacheClock = (n.cacheClock + 1) % len(n.cache)
	copy(n.cache[slot][:], raw[:keyLen])
	n.cacheLen[slot] = uint8(keyLen)
	return false
}

func (n *Node[BearerT, B]) checkAndUpdateRPLLocked(src uint16, ivIndex, seq uint32) bool {
	for i := range n.rpl {
		if n.rpl[i].valid && n.rpl[i].src == src {
			if ivIndex < n.rpl[i].ivIndex || (ivIndex == n.rpl[i].ivIndex && seq <= n.rpl[i].lastSeq) {
				return false
			}
			n.rpl[i].ivIndex = ivIndex
			n.rpl[i].lastSeq = seq
			return true
		}
	}
	slot := n.rplClock
	n.rplClock = (n.rplClock + 1) % len(n.rpl)
	n.rpl[slot] = rplEntry{src: src, ivIndex: ivIndex, lastSeq: seq, valid: true}
	return true
}

func (n *Node[BearerT, B]) isAddressedToMeLocked(dst uint16) bool {
	if dst == n.unicastAddr || dst == AddrAllNodes || (n.relayEnable && dst == AddrAllRelays) {
		return true
	}
	if ClassifyAddress(dst) == AddressGroup {
		for _, g := range n.subList {
			if g != 0 && g == dst {
				return true
			}
		}
	}
	return false
}

// HandleNetworkPDU processes an incoming raw Network PDU (from ADTypeMeshMessage 0x2A),
// performing de-obfuscation, NetMIC authentication, duplicate & replay filtering,
// optional managed-flooding relay (if TTL >= 2 and not unicast to us), and Upper
// Transport Access decryption.
func (n *Node[BearerT, B]) HandleNetworkPDU(raw []byte) error {
	n.mu.Lock()
	if !n.provisioned {
		n.mu.Unlock()
		return ErrUnprovisioned
	}
	if n.isDuplicateLocked(raw) {
		n.mu.Unlock()
		return ErrDuplicate
	}

	var pdu NetworkPDU
	usedIV, err := DecryptNetworkPDU(n.block, &n.netKeys, n.ivIndex, raw, &pdu)
	if err != nil {
		n.mu.Unlock()
		return err
	}
	if pdu.Src == n.unicastAddr {
		n.mu.Unlock()
		return ErrDuplicate
	}
	if !n.checkAndUpdateRPLLocked(pdu.Src, usedIV, pdu.Seq) {
		n.mu.Unlock()
		return ErrReplay
	}

	forMe := n.isAddressedToMeLocked(pdu.Dst)
	shouldRelay := n.relayEnable && pdu.TTL >= 2 && pdu.Dst != n.unicastAddr
	var relayWire [MaxNetworkPDULen]byte
	var relayLen int
	if shouldRelay {
		relayPDU := pdu
		relayPDU.TTL--
		if w, rErr := EncryptNetworkPDU(n.block, &n.netKeys, usedIV, &relayPDU, relayWire[:]); rErr == nil {
			relayLen = len(w)
			// Cache our own relayed bytes so loopback scans ignore it.
			_ = n.isDuplicateLocked(w)
		}
	}

	var cb func(AccessMessage)
	var delivered AccessMessage
	var haveMsg bool
	var procErr error

	if forMe && !pdu.CTL && pdu.TransportLen >= 5 {
		delivered, haveMsg, procErr = n.decryptAccessTransportLocked(&pdu, usedIV)
		cb = n.onAccess
	}
	bearer := n.bearer
	n.mu.Unlock()

	if relayLen > 0 {
		_ = bearer.SendAD(ADTypeMeshMessage, relayWire[:relayLen])
	}
	if procErr != nil {
		return procErr
	}
	if haveMsg && cb != nil {
		cb(delivered)
	}
	return nil
}

func (n *Node[BearerT, B]) decryptUpperAccessLocked(akf bool, aid uint8, aszmic bool, seqAuth uint32, src, dst uint16, ivIndex uint32, cipherAndMIC []byte, plainOut []byte) ([]byte, int, error) {
	micSize := 4
	if aszmic {
		micSize = 8
	}
	if !akf {
		nonce := buildAppOrDevNonce(true, aszmic, seqAuth, src, dst, ivIndex)
		dec, err := meshCCMOpen(n.block, n.devKey, nonce[:], nil, cipherAndMIC, micSize, plainOut)
		return dec, -1, err
	}
	var lastErr error = ErrAIDMismatch
	for idx := range n.appKeys {
		if !n.appKeys[idx].Valid || n.appKeys[idx].AID != aid {
			continue
		}
		nonce := buildAppOrDevNonce(false, aszmic, seqAuth, src, dst, ivIndex)
		dec, err := meshCCMOpen(n.block, n.appKeys[idx].AppKey, nonce[:], nil, cipherAndMIC, micSize, plainOut)
		if err == nil {
			return dec, idx, nil
		}
		lastErr = err
	}
	return nil, -1, lastErr
}

func (n *Node[BearerT, B]) decryptAccessTransportLocked(pdu *NetworkPDU, ivIndex uint32) (AccessMessage, bool, error) {
	var msg AccessMessage
	hdr0 := pdu.TransportPDU[0]
	seg := (hdr0 & 0x80) != 0
	akf := (hdr0 & 0x40) != 0
	aid := hdr0 & 0x3F

	if !seg {
		var plain [16]byte
		dec, appIdx, err := n.decryptUpperAccessLocked(akf, aid, false, pdu.Seq, pdu.Src, pdu.Dst, ivIndex, pdu.TransportPDU[1:pdu.TransportLen], plain[:])
		if err != nil {
			return msg, false, err
		}
		op, params, err := DecodeOpcode(dec)
		if err != nil {
			return msg, false, err
		}
		paramCopy := make([]byte, len(params))
		copy(paramCopy, params)
		return AccessMessage{
			Src:     pdu.Src,
			Dst:     pdu.Dst,
			TTL:     pdu.TTL,
			Seq:     pdu.Seq,
			Opcode:  op,
			Params:  paramCopy,
			UsedDev: !akf,
			AppIdx:  appIdx,
		}, true, nil
	}

	if pdu.TransportLen < 5 {
		return msg, false, ErrInvalidPDU
	}
	segHdr := uint32(pdu.TransportPDU[1])<<16 | uint32(pdu.TransportPDU[2])<<8 | uint32(pdu.TransportPDU[3])
	szmic := ((segHdr >> 23) & 1) != 0
	seqZero := uint16((segHdr >> 10) & 0x1FFF)
	segO := uint8((segHdr >> 5) & 0x1F)
	segN := uint8(segHdr & 0x1F)
	if segO > segN || segN >= MaxSegmentsPerMsg {
		return msg, false, ErrInvalidPDU
	}

	// Reconstruct 24-bit SeqAuth from pdu.Seq and 13-bit SeqZero (Mesh Profile §3.5.3.1).
	seqAuth := (pdu.Seq &^ 0x1FFF) | uint32(seqZero)
	if seqAuth > pdu.Seq {
		seqAuth -= 0x2000
	}

	slot := -1
	for i := range n.reasm {
		if n.reasm[i].active && n.reasm[i].src == pdu.Src && n.reasm[i].seqAuth == seqAuth {
			slot = i
			break
		}
	}
	if slot < 0 {
		slot = 0
		for i := range n.reasm {
			if !n.reasm[i].active {
				slot = i
				break
			}
		}
		n.reasm[slot] = segReassembly{
			active:  true,
			src:     pdu.Src,
			dst:     pdu.Dst,
			akf:     akf,
			aid:     aid,
			szmic:   szmic,
			seqZero: seqZero,
			seqAuth: seqAuth,
			ivIndex: ivIndex,
			segN:    segN,
			ttl:     pdu.TTL,
		}
	}

	r := &n.reasm[slot]
	chunk := pdu.TransportPDU[4:pdu.TransportLen]
	off := int(segO) * SegAccessChunkLen
	copy(r.buf[off:off+len(chunk)], chunk)
	if end := off + len(chunk); end > r.totalLen {
		r.totalLen = end
	}
	r.gotMask |= 1 << segO

	fullMask := uint32((uint64(1) << (segN + 1)) - 1)
	if (r.gotMask & fullMask) != fullMask {
		return msg, false, ErrIncompleteSeg
	}
	r.active = false

	var plain [MaxSegAccessLen]byte
	dec, appIdx, err := n.decryptUpperAccessLocked(r.akf, r.aid, r.szmic, r.seqAuth, r.src, r.dst, r.ivIndex, r.buf[:r.totalLen], plain[:])
	if err != nil {
		return msg, false, err
	}
	op, params, err := DecodeOpcode(dec)
	if err != nil {
		return msg, false, err
	}
	paramCopy := make([]byte, len(params))
	copy(paramCopy, params)
	return AccessMessage{
		Src:     r.src,
		Dst:     r.dst,
		TTL:     r.ttl,
		Seq:     r.seqAuth,
		Opcode:  op,
		Params:  paramCopy,
		UsedDev: !r.akf,
		AppIdx:  appIdx,
	}, true, nil
}
