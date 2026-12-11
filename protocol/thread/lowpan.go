// Package thread implements a portable Thread 1.3 IPv6/6LoWPAN adaptation layer
// (RFC 6282 IPHC + NHC-UDP compression, RFC 4944 FRAG1/FRAGN fragmentation and
// reassembly, link-local and mesh-local RLOC16/EID IPv6 addressing) and Mesh
// Link Establishment (MLE, UDP port 19788, Thread key derivation and
// AES-128-CCM* MLE security) over any IEEE 802.15.4 Link.
//
// AES runs on the aes.Block given to NewNode and to the MLE codec, so a
// hardware engine (for example the nRF52840 ECB) is selected by type.
package thread

import (
	"encoding/binary"
	"errors"
)

const (
	MLEUDPPort           uint16 = 19788 // 0x4D4C
	ThreadManagementPort uint16 = 61631 // 0xF0BF (Thread TMF CoAP port)
	IPv6NextHeaderUDP    uint8  = 17

	MaxIPv6DatagramSize = 1280
	MaxSingleFrame6Lo   = 96
)

var (
	ErrPacketTooLarge  = errors.New("thread: IPv6/6LoWPAN datagram exceeds buffer")
	ErrMalformedPacket = errors.New("thread: malformed 6LoWPAN or MLE packet")
	ErrBadUDPChecksum  = errors.New("thread: UDP IPv6 checksum mismatch")
	ErrAuthFailed      = errors.New("thread: MLE or MAC CCM* authentication failed")
	ErrIncompleteFrag  = errors.New("thread: awaiting remaining 6LoWPAN fragments")
)

// LinkLocalAllNodes is ff02::1.
var LinkLocalAllNodes = [16]byte{0xFF, 0x02, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x01}

// LinkLocalAllRouters is ff02::2.
var LinkLocalAllRouters = [16]byte{0xFF, 0x02, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x02}

// EUI64ToIID converts a 64-bit IEEE EUI-64 into an RFC 4291 IPv6 Interface Identifier
// by inverting the Universal/Local bit (bit 1 of byte 0).
func EUI64ToIID(extAddr [8]byte) [8]byte {
	iid := extAddr
	iid[0] ^= 0x02
	return iid
}

// IIDToEUI64 converts an RFC 4291 modified EUI-64 IID back to a 64-bit MAC extended address.
func IIDToEUI64(iid [8]byte) [8]byte {
	ext := iid
	ext[0] ^= 0x02
	return ext
}

// LinkLocalAddr derives a Thread node's fe80::/64 link-local IPv6 address from its 802.15.4 EUI-64.
func LinkLocalAddr(extAddr [8]byte) [16]byte {
	var ip [16]byte
	ip[0] = 0xFE
	ip[1] = 0x80
	iid := EUI64ToIID(extAddr)
	copy(ip[8:16], iid[:])
	return ip
}

// MeshLocalRLOCAddr derives a Thread node's Routing Locator (RLOC) IPv6 address
// (<MeshLocalPrefix64>:0000:00ff:fe00:<RLOC16>).
func MeshLocalRLOCAddr(meshLocalPrefix [8]byte, rloc16 uint16) [16]byte {
	var ip [16]byte
	copy(ip[0:8], meshLocalPrefix[:])
	ip[11] = 0xFF
	ip[12] = 0xFE
	binary.BigEndian.PutUint16(ip[14:16], rloc16)
	return ip
}

// MakeRLOC16 constructs a 16-bit Thread RLOC16 from a 6-bit Router ID (0..62) and 9-bit Child ID (0 = Router).
func MakeRLOC16(routerID uint8, childID uint16) uint16 {
	return (uint16(routerID&0x3F) << 10) | (childID & 0x01FF)
}

// UDPDatagram represents an uncompressed IPv6/UDP datagram.
type UDPDatagram struct {
	SrcIP    [16]byte
	DstIP    [16]byte
	HopLimit uint8
	SrcPort  uint16
	DstPort  uint16
	Payload  []byte
}

// UDPChecksum computes the RFC 2460 / RFC 768 16-bit one's complement IPv6 UDP checksum.
func UDPChecksum(srcIP, dstIP [16]byte, srcPort, dstPort uint16, payload []byte) uint16 {
	udpLen := uint32(8 + len(payload))
	var sum uint32
	for i := 0; i < 16; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(srcIP[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(dstIP[i : i+2]))
	}
	sum += uint32(udpLen >> 16)
	sum += uint32(udpLen & 0xFFFF)
	sum += uint32(IPv6NextHeaderUDP)

	sum += uint32(srcPort)
	sum += uint32(dstPort)
	sum += uint32(udpLen & 0xFFFF)

	for i := 0; i+1 < len(payload); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(payload[i : i+2]))
	}
	if len(payload)%2 == 1 {
		sum += uint32(payload[len(payload)-1]) << 8
	}

	for (sum >> 16) != 0 {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	csum := ^uint16(sum)
	if csum == 0 {
		return 0xFFFF
	}
	return csum
}

func isLinkLocal64(ip [16]byte) bool {
	if ip[0] != 0xFE || ip[1] != 0x80 {
		return false
	}
	for i := 2; i < 8; i++ {
		if ip[i] != 0 {
			return false
		}
	}
	return true
}

func hasPrefix64(ip [16]byte, pfx [8]byte) bool {
	if pfx == ([8]byte{}) {
		return false
	}
	for i := 0; i < 8; i++ {
		if ip[i] != pfx[i] {
			return false
		}
	}
	return true
}

func isShortIID(iid []byte) (uint16, bool) {
	if iid[0] == 0x00 && iid[1] == 0x00 && iid[2] == 0x00 &&
		iid[3] == 0xFF && iid[4] == 0xFE && iid[5] == 0x00 {
		return binary.BigEndian.Uint16(iid[6:8]), true
	}
	return 0, false
}

func isFF02ShortMulticast(ip [16]byte) (byte, bool) {
	if ip[0] != 0xFF || ip[1] != 0x02 {
		return 0, false
	}
	for i := 2; i < 15; i++ {
		if ip[i] != 0 {
			return 0, false
		}
	}
	return ip[15], true
}

// Compress6LoWPANUDP compresses d into RFC 6282 IPHC + NHC-UDP format in dst,
// eliding link-local fe80::/64 and Context-0 Mesh-Local prefixes as well as
// 802.15.4 EUI-64 / RLOC16 Interface Identifiers whenever possible.
func Compress6LoWPANUDP(d *UDPDatagram, meshLocalPrefix [8]byte, linkSrcExt *[8]byte, linkSrcShort *uint16, linkDstExt *[8]byte, linkDstShort *uint16, dst []byte) (int, error) {
	if len(dst) < 40+len(d.Payload) {
		return 0, ErrPacketTooLarge
	}

	// IPHC base: 011 (3b) | TF=11 (elide TC/FL) | NH=1 (NHC-UDP) | HLIM(2b)
	iphc0 := byte(0x60 | 0x18 | 0x04)
	var iphc1 byte
	inlineHlim := false
	hlim := d.HopLimit
	if hlim == 0 {
		hlim = 64
	}
	switch hlim {
	case 1:
		iphc0 |= 0x01
	case 64:
		iphc0 |= 0x02
	case 255:
		iphc0 |= 0x03
	default:
		inlineHlim = true
	}

	// Determine Source Address compression (SAC / SAM).
	var srcInline []byte
	var srcInlineBuf [16]byte
	if isLinkLocal64(d.SrcIP) {
		// SAC = 0 (stateless fe80::/64)
		var wantIID [8]byte
		hasLinkExt := false
		if linkSrcExt != nil {
			wantIID = EUI64ToIID(*linkSrcExt)
			hasLinkExt = true
		}
		shortVal, isShort := isShortIID(d.SrcIP[8:16])
		switch {
		case hasLinkExt && d.SrcIP[8] == wantIID[0] && d.SrcIP[9] == wantIID[1] &&
			d.SrcIP[10] == wantIID[2] && d.SrcIP[11] == wantIID[3] &&
			d.SrcIP[12] == wantIID[4] && d.SrcIP[13] == wantIID[5] &&
			d.SrcIP[14] == wantIID[6] && d.SrcIP[15] == wantIID[7]:
			iphc1 |= 0x30 // SAM=11 (fully elided from MAC EUI-64)
		case isShort && linkSrcShort != nil && *linkSrcShort == shortVal:
			iphc1 |= 0x30 // SAM=11 (fully elided from MAC 16-bit short)
		case isShort:
			iphc1 |= 0x20 // SAM=10 (16-bit inline)
			binary.BigEndian.PutUint16(srcInlineBuf[:2], shortVal)
			srcInline = srcInlineBuf[:2]
		default:
			iphc1 |= 0x10 // SAM=01 (64-bit IID inline)
			copy(srcInlineBuf[:8], d.SrcIP[8:16])
			srcInline = srcInlineBuf[:8]
		}
	} else if hasPrefix64(d.SrcIP, meshLocalPrefix) {
		// SAC = 1 (Context 0 = MeshLocalPrefix; SCI=0, DCI=0 -> CID bit not needed!)
		iphc1 |= 0x40
		shortVal, isShort := isShortIID(d.SrcIP[8:16])
		switch {
		case isShort && linkSrcShort != nil && *linkSrcShort == shortVal:
			iphc1 |= 0x30 // SAM=11
		case isShort:
			iphc1 |= 0x20 // SAM=10
			binary.BigEndian.PutUint16(srcInlineBuf[:2], shortVal)
			srcInline = srcInlineBuf[:2]
		default:
			iphc1 |= 0x10 // SAM=01
			copy(srcInlineBuf[:8], d.SrcIP[8:16])
			srcInline = srcInlineBuf[:8]
		}
	} else {
		// SAC=0, SAM=00: full 128-bit source IP inline.
		copy(srcInlineBuf[:16], d.SrcIP[:])
		srcInline = srcInlineBuf[:16]
	}

	// Determine Destination Address compression (M / DAC / DAM).
	var dstInline []byte
	var dstInlineBuf [16]byte
	if d.DstIP[0] == 0xFF {
		iphc1 |= 0x08 // M=1 (Multicast)
		if m8, ok := isFF02ShortMulticast(d.DstIP); ok {
			iphc1 |= 0x03 // DAC=0, DAM=11 (8-bit ff02::XX)
			dstInlineBuf[0] = m8
			dstInline = dstInlineBuf[:1]
		} else {
			// DAC=0, DAM=00 (128-bit multicast inline)
			copy(dstInlineBuf[:16], d.DstIP[:])
			dstInline = dstInlineBuf[:16]
		}
	} else if isLinkLocal64(d.DstIP) {
		var wantIID [8]byte
		hasLinkExt := false
		if linkDstExt != nil {
			wantIID = EUI64ToIID(*linkDstExt)
			hasLinkExt = true
		}
		shortVal, isShort := isShortIID(d.DstIP[8:16])
		switch {
		case hasLinkExt && d.DstIP[8] == wantIID[0] && d.DstIP[9] == wantIID[1] &&
			d.DstIP[10] == wantIID[2] && d.DstIP[11] == wantIID[3] &&
			d.DstIP[12] == wantIID[4] && d.DstIP[13] == wantIID[5] &&
			d.DstIP[14] == wantIID[6] && d.DstIP[15] == wantIID[7]:
			iphc1 |= 0x03 // DAM=11
		case isShort && linkDstShort != nil && *linkDstShort == shortVal:
			iphc1 |= 0x03 // DAM=11
		case isShort:
			iphc1 |= 0x02 // DAM=10
			binary.BigEndian.PutUint16(dstInlineBuf[:2], shortVal)
			dstInline = dstInlineBuf[:2]
		default:
			iphc1 |= 0x01 // DAM=01
			copy(dstInlineBuf[:8], d.DstIP[8:16])
			dstInline = dstInlineBuf[:8]
		}
	} else if hasPrefix64(d.DstIP, meshLocalPrefix) {
		iphc1 |= 0x04 // DAC=1 (Context 0)
		shortVal, isShort := isShortIID(d.DstIP[8:16])
		switch {
		case isShort && linkDstShort != nil && *linkDstShort == shortVal:
			iphc1 |= 0x03
		case isShort:
			iphc1 |= 0x02
			binary.BigEndian.PutUint16(dstInlineBuf[:2], shortVal)
			dstInline = dstInlineBuf[:2]
		default:
			iphc1 |= 0x01
			copy(dstInlineBuf[:8], d.DstIP[8:16])
			dstInline = dstInlineBuf[:8]
		}
	} else {
		copy(dstInlineBuf[:16], d.DstIP[:])
		dstInline = dstInlineBuf[:16]
	}

	p := 0
	dst[p] = iphc0
	dst[p+1] = iphc1
	p += 2
	if inlineHlim {
		dst[p] = hlim
		p++
	}
	p += copy(dst[p:], srcInline)
	p += copy(dst[p:], dstInline)

	// NHC-UDP (11110 | C=0 checksum inline | P[1:0] port compression).
	nhc := byte(0xF0)
	src4 := d.SrcPort >= 0xF0B0 && d.SrcPort <= 0xF0BF
	dst4 := d.DstPort >= 0xF0B0 && d.DstPort <= 0xF0BF
	src8 := (d.SrcPort & 0xFF00) == 0xF000
	dst8 := (d.DstPort & 0xFF00) == 0xF000

	switch {
	case src4 && dst4:
		nhc |= 0x03
		dst[p] = nhc
		dst[p+1] = byte(((d.SrcPort - 0xF0B0) << 4) | (d.DstPort - 0xF0B0))
		p += 2
	case src8 && !dst8:
		nhc |= 0x02
		dst[p] = nhc
		dst[p+1] = byte(d.SrcPort & 0xFF)
		binary.BigEndian.PutUint16(dst[p+2:p+4], d.DstPort)
		p += 4
	case !src8 && dst8:
		nhc |= 0x01
		dst[p] = nhc
		binary.BigEndian.PutUint16(dst[p+1:p+3], d.SrcPort)
		dst[p+3] = byte(d.DstPort & 0xFF)
		p += 4
	default:
		dst[p] = nhc
		binary.BigEndian.PutUint16(dst[p+1:p+3], d.SrcPort)
		binary.BigEndian.PutUint16(dst[p+3:p+5], d.DstPort)
		p += 5
	}

	csum := UDPChecksum(d.SrcIP, d.DstIP, d.SrcPort, d.DstPort, d.Payload)
	binary.BigEndian.PutUint16(dst[p:p+2], csum)
	p += 2
	p += copy(dst[p:], d.Payload)
	return p, nil
}

// Decompress6LoWPANUDP decompresses an RFC 6282 IPHC + NHC-UDP packet and verifies
// the IPv6 UDP pseudo-header checksum.
func Decompress6LoWPANUDP(raw []byte, meshLocalPrefix [8]byte, linkSrcExt *[8]byte, linkSrcShort *uint16, linkDstExt *[8]byte, linkDstShort *uint16) (UDPDatagram, error) {
	var out UDPDatagram
	if len(raw) < 4 || (raw[0]&0xE0) != 0x60 {
		return out, ErrMalformedPacket
	}
	iphc0, iphc1 := raw[0], raw[1]
	p := 2

	if (iphc1 & 0x80) != 0 { // CID byte present
		if p+1 > len(raw) {
			return out, ErrMalformedPacket
		}
		p++
	}

	// Traffic Class & Flow Label (TF bits 4:3)
	switch (iphc0 >> 3) & 0x03 {
	case 0:
		p += 4
	case 1:
		p += 3
	case 2:
		p += 1
	case 3:
	}
	if p > len(raw) {
		return out, ErrMalformedPacket
	}

	nhCompressed := (iphc0 & 0x04) != 0
	if !nhCompressed {
		if p+1 > len(raw) || raw[p] != IPv6NextHeaderUDP {
			return out, ErrMalformedPacket
		}
		p++
	}

	switch iphc0 & 0x03 {
	case 0:
		if p+1 > len(raw) {
			return out, ErrMalformedPacket
		}
		out.HopLimit = raw[p]
		p++
	case 1:
		out.HopLimit = 1
	case 2:
		out.HopLimit = 64
	case 3:
		out.HopLimit = 255
	}

	// Source IP
	sac := (iphc1 & 0x40) != 0
	sam := (iphc1 >> 4) & 0x03
	if !sac && sam == 0 {
		if p+16 > len(raw) {
			return out, ErrMalformedPacket
		}
		copy(out.SrcIP[:], raw[p:p+16])
		p += 16
	} else {
		if sac {
			copy(out.SrcIP[0:8], meshLocalPrefix[:])
		} else {
			out.SrcIP[0] = 0xFE
			out.SrcIP[1] = 0x80
		}
		switch sam {
		case 1:
			if p+8 > len(raw) {
				return out, ErrMalformedPacket
			}
			copy(out.SrcIP[8:16], raw[p:p+8])
			p += 8
		case 2:
			if p+2 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.SrcIP[11] = 0xFF
			out.SrcIP[12] = 0xFE
			copy(out.SrcIP[14:16], raw[p:p+2])
			p += 2
		case 3:
			switch {
			case !sac && linkSrcExt != nil:
				iid := EUI64ToIID(*linkSrcExt)
				copy(out.SrcIP[8:16], iid[:])
			case linkSrcShort != nil:
				out.SrcIP[11] = 0xFF
				out.SrcIP[12] = 0xFE
				binary.BigEndian.PutUint16(out.SrcIP[14:16], *linkSrcShort)
			case linkSrcExt != nil:
				iid := EUI64ToIID(*linkSrcExt)
				copy(out.SrcIP[8:16], iid[:])
			default:
				return out, ErrMalformedPacket
			}
		}
	}

	// Destination IP
	mcast := (iphc1 & 0x08) != 0
	dac := (iphc1 & 0x04) != 0
	dam := iphc1 & 0x03
	if mcast {
		if !dac && dam == 3 {
			if p+1 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.DstIP[0] = 0xFF
			out.DstIP[1] = 0x02
			out.DstIP[15] = raw[p]
			p++
		} else if !dac && dam == 0 {
			if p+16 > len(raw) {
				return out, ErrMalformedPacket
			}
			copy(out.DstIP[:], raw[p:p+16])
			p += 16
		} else {
			return out, ErrMalformedPacket
		}
	} else if !dac && dam == 0 {
		if p+16 > len(raw) {
			return out, ErrMalformedPacket
		}
		copy(out.DstIP[:], raw[p:p+16])
		p += 16
	} else {
		if dac {
			copy(out.DstIP[0:8], meshLocalPrefix[:])
		} else {
			out.DstIP[0] = 0xFE
			out.DstIP[1] = 0x80
		}
		switch dam {
		case 1:
			if p+8 > len(raw) {
				return out, ErrMalformedPacket
			}
			copy(out.DstIP[8:16], raw[p:p+8])
			p += 8
		case 2:
			if p+2 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.DstIP[11] = 0xFF
			out.DstIP[12] = 0xFE
			copy(out.DstIP[14:16], raw[p:p+2])
			p += 2
		case 3:
			switch {
			case !dac && linkDstExt != nil:
				iid := EUI64ToIID(*linkDstExt)
				copy(out.DstIP[8:16], iid[:])
			case linkDstShort != nil:
				out.DstIP[11] = 0xFF
				out.DstIP[12] = 0xFE
				binary.BigEndian.PutUint16(out.DstIP[14:16], *linkDstShort)
			case linkDstExt != nil:
				iid := EUI64ToIID(*linkDstExt)
				copy(out.DstIP[8:16], iid[:])
			default:
				return out, ErrMalformedPacket
			}
		}
	}

	// Decode UDP header (either NHC-UDP or uncompressed 8-byte UDP header).
	var rxChecksum uint16
	if nhCompressed {
		if p+1 > len(raw) || (raw[p]&0xF8) != 0xF0 {
			return out, ErrMalformedPacket
		}
		nhc := raw[p]
		p++
		if (nhc & 0x04) != 0 { // Checksum elided is forbidden in 6LoWPAN without upper auth
			return out, ErrMalformedPacket
		}
		switch nhc & 0x03 {
		case 0:
			if p+4 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.SrcPort = binary.BigEndian.Uint16(raw[p : p+2])
			out.DstPort = binary.BigEndian.Uint16(raw[p+2 : p+4])
			p += 4
		case 1:
			if p+3 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.SrcPort = binary.BigEndian.Uint16(raw[p : p+2])
			out.DstPort = 0xF000 | uint16(raw[p+2])
			p += 3
		case 2:
			if p+3 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.SrcPort = 0xF000 | uint16(raw[p])
			out.DstPort = binary.BigEndian.Uint16(raw[p+1 : p+3])
			p += 3
		case 3:
			if p+1 > len(raw) {
				return out, ErrMalformedPacket
			}
			out.SrcPort = 0xF0B0 + uint16(raw[p]>>4)
			out.DstPort = 0xF0B0 + uint16(raw[p]&0x0F)
			p++
		}
		if p+2 > len(raw) {
			return out, ErrMalformedPacket
		}
		rxChecksum = binary.BigEndian.Uint16(raw[p : p+2])
		p += 2
	} else {
		if p+8 > len(raw) {
			return out, ErrMalformedPacket
		}
		out.SrcPort = binary.BigEndian.Uint16(raw[p : p+2])
		out.DstPort = binary.BigEndian.Uint16(raw[p+2 : p+4])
		rxChecksum = binary.BigEndian.Uint16(raw[p+6 : p+8])
		p += 8
	}

	out.Payload = make([]byte, len(raw)-p)
	copy(out.Payload, raw[p:])

	wantCS := UDPChecksum(out.SrcIP, out.DstIP, out.SrcPort, out.DstPort, out.Payload)
	if rxChecksum != wantCS {
		return out, ErrBadUDPChecksum
	}
	return out, nil
}

// Fragment6LoWPAN splits a compressed 6LoWPAN packet larger than maxFramePayload
// into RFC 4944 FRAG1 (0xC0) and FRAGN (0xE0) frames (8-byte offset units).
func Fragment6LoWPAN(compressed []byte, tag uint16, maxFramePayload int) ([][]byte, error) {
	if maxFramePayload < 16 {
		return nil, ErrPacketTooLarge
	}
	if len(compressed) <= maxFramePayload {
		single := make([]byte, len(compressed))
		copy(single, compressed)
		return [][]byte{single}, nil
	}
	if len(compressed) > MaxIPv6DatagramSize {
		return nil, ErrPacketTooLarge
	}

	dgramSize := uint16(len(compressed))
	var frags [][]byte

	// FRAG1: 4-byte header (11000 | size[10:0], tag[15:0]), payload multiple of 8 bytes.
	firstCap := ((maxFramePayload - 4) / 8) * 8
	if firstCap <= 0 {
		return nil, ErrPacketTooLarge
	}
	if firstCap > len(compressed) {
		firstCap = len(compressed)
	}
	f1 := make([]byte, 4+firstCap)
	binary.BigEndian.PutUint16(f1[0:2], 0xC000|(dgramSize&0x07FF))
	binary.BigEndian.PutUint16(f1[2:4], tag)
	copy(f1[4:], compressed[:firstCap])
	frags = append(frags, f1)

	off := firstCap
	for off < len(compressed) {
		rem := len(compressed) - off
		chunk := ((maxFramePayload - 5) / 8) * 8
		if rem <= maxFramePayload-5 {
			chunk = rem
		}
		fn := make([]byte, 5+chunk)
		binary.BigEndian.PutUint16(fn[0:2], 0xE000|(dgramSize&0x07FF))
		binary.BigEndian.PutUint16(fn[2:4], tag)
		fn[4] = byte(off / 8)
		copy(fn[5:], compressed[off:off+chunk])
		frags = append(frags, fn)
		off += chunk
	}
	return frags, nil
}

// Reassembler reassembles RFC 4944 FRAG1 / FRAGN 6LoWPAN fragments.
type Reassembler struct {
	active   bool
	tag      uint16
	size     int
	received int
	buf      [MaxIPv6DatagramSize]byte
}

// Push accepts an incoming 6LoWPAN MAC payload. Unfragmented packets return
// immediately; fragmented packets return ErrIncompleteFrag until all bytes arrive.
func (r *Reassembler) Push(framePayload []byte) ([]byte, error) {
	if len(framePayload) < 2 {
		return nil, ErrMalformedPacket
	}
	dispatch := framePayload[0] & 0xF8
	if dispatch != 0xC0 && dispatch != 0xE0 {
		return framePayload, nil
	}

	dgramSize := int(binary.BigEndian.Uint16(framePayload[0:2]) & 0x07FF)
	if dgramSize == 0 || dgramSize > MaxIPv6DatagramSize {
		return nil, ErrPacketTooLarge
	}
	if len(framePayload) < 4 {
		return nil, ErrMalformedPacket
	}
	tag := binary.BigEndian.Uint16(framePayload[2:4])

	var offset int
	var data []byte
	if dispatch == 0xC0 { // FRAG1
		offset = 0
		data = framePayload[4:]
		r.active = true
		r.tag = tag
		r.size = dgramSize
		r.received = 0
	} else { // FRAGN
		if len(framePayload) < 5 {
			return nil, ErrMalformedPacket
		}
		if !r.active || r.tag != tag || r.size != dgramSize {
			r.active = true
			r.tag = tag
			r.size = dgramSize
			r.received = 0
		}
		offset = int(framePayload[4]) * 8
		data = framePayload[5:]
	}

	if offset+len(data) > r.size {
		return nil, ErrMalformedPacket
	}
	copy(r.buf[offset:offset+len(data)], data)
	r.received += len(data)
	if r.received < r.size {
		return nil, ErrIncompleteFrag
	}
	r.active = false
	out := make([]byte, r.size)
	copy(out, r.buf[:r.size])
	return out, nil
}
