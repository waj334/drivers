// Package ndef implements a zero-allocation NFC Data Exchange Format
// (NFC Forum NDEF 1.0) record and message codec, with helpers for the URI and
// Text record type definitions. It has no dependency on a tag type or an NFC
// front end.
package ndef

import (
	"encoding/binary"
	"errors"
	"strings"
)

// NDEF Type Name Format (TNF) values (3-bit field in record header).
const (
	TNFEmpty       uint8 = 0x00
	TNFWellKnown   uint8 = 0x01
	TNFMedia       uint8 = 0x02
	TNFAbsoluteURI uint8 = 0x03
	TNFExternal    uint8 = 0x04
	TNFUnknown     uint8 = 0x05
	TNFUnchanged   uint8 = 0x06
)

// NDEF header flag bits.
const (
	ndefFlagMB uint8 = 1 << 7 // Message Begin
	ndefFlagME uint8 = 1 << 6 // Message End
	ndefFlagCF uint8 = 1 << 5 // Chunk Flag
	ndefFlagSR uint8 = 1 << 4 // Short Record (1-byte payload length)
	ndefFlagIL uint8 = 1 << 3 // ID Length present
)

var (
	ErrBufferTooSmall = errors.New("ndef: destination buffer too small")
	ErrMalformedNDEF  = errors.New("ndef: malformed NDEF message")
	ErrUnsupportedRec = errors.New("ndef: unsupported NDEF record type")
)

// NFC Forum URI Record Type Definition (RTD URI 1.0) prefix table (codes 0x00..0x23).
var uriPrefixes = [...]string{
	0x00: "",
	0x01: "http://www.",
	0x02: "https://www.",
	0x03: "http://",
	0x04: "https://",
	0x05: "tel:",
	0x06: "mailto:",
	0x07: "ftp://anonymous:anonymous@",
	0x08: "ftp://ftp.",
	0x09: "ftps://",
	0x0A: "sftp://",
	0x0B: "smb://",
	0x0C: "nfs://",
	0x0D: "ftp://",
	0x0E: "dav://",
	0x0F: "news:",
	0x10: "telnet://",
	0x11: "imap:",
	0x12: "rtsp://",
	0x13: "urn:",
	0x14: "pop:",
	0x15: "sip:",
	0x16: "sips:",
	0x17: "tftp:",
	0x18: "btspp://",
	0x19: "btl2cap://",
	0x1A: "btgoep://",
	0x1B: "tcpobex://",
	0x1C: "irdaobex://",
	0x1D: "file://",
	0x1E: "urn:epc:id:",
	0x1F: "urn:epc:tag:",
	0x20: "urn:epc:pat:",
	0x21: "urn:epc:raw:",
	0x22: "urn:epc:",
	0x23: "urn:nfc:",
}

// Record represents a single NDEF Record.
type Record struct {
	TNF     uint8
	Type    []byte
	ID      []byte
	Payload []byte
}

// NewURIRecord builds an NFC Forum Well-Known URI ("U") NDEF Record, automatically
// applying RTD URI prefix compression (e.g. 0x04 for "https://").
func NewURIRecord(uri string) Record {
	bestCode := byte(0x00)
	bestLen := 0
	for code := 1; code < len(uriPrefixes); code++ {
		p := uriPrefixes[code]
		if len(p) > bestLen && strings.HasPrefix(uri, p) {
			bestCode = byte(code)
			bestLen = len(p)
		}
	}
	rem := uri[bestLen:]
	payload := make([]byte, 1+len(rem))
	payload[0] = bestCode
	copy(payload[1:], rem)
	return Record{
		TNF:     TNFWellKnown,
		Type:    []byte{'U'},
		Payload: payload,
	}
}

// DecodeURI expands a Well-Known URI ("U") NDEF Record back into its full URI string.
func DecodeURI(r Record) (string, error) {
	if r.TNF != TNFWellKnown || len(r.Type) != 1 || r.Type[0] != 'U' || len(r.Payload) < 1 {
		return "", ErrUnsupportedRec
	}
	code := int(r.Payload[0])
	prefix := ""
	if code < len(uriPrefixes) {
		prefix = uriPrefixes[code]
	}
	return prefix + string(r.Payload[1:]), nil
}

// NewTextRecord builds an NFC Forum Well-Known UTF-8 Text ("T") NDEF Record
// with an IANA language tag (e.g. "en").
func NewTextRecord(lang, text string) Record {
	if len(lang) == 0 {
		lang = "en"
	}
	if len(lang) > 63 {
		lang = lang[:63]
	}
	payload := make([]byte, 1+len(lang)+len(text))
	payload[0] = byte(len(lang) & 0x3F) // Bit 7 = 0 (UTF-8)
	copy(payload[1:1+len(lang)], lang)
	copy(payload[1+len(lang):], text)
	return Record{
		TNF:     TNFWellKnown,
		Type:    []byte{'T'},
		Payload: payload,
	}
}

// DecodeText extracts the language code and UTF-8 text from a Well-Known Text ("T") NDEF Record.
func DecodeText(r Record) (lang, text string, err error) {
	if r.TNF != TNFWellKnown || len(r.Type) != 1 || r.Type[0] != 'T' || len(r.Payload) < 1 {
		return "", "", ErrUnsupportedRec
	}
	langLen := int(r.Payload[0] & 0x3F)
	if 1+langLen > len(r.Payload) {
		return "", "", ErrMalformedNDEF
	}
	return string(r.Payload[1 : 1+langLen]), string(r.Payload[1+langLen:]), nil
}

// NewMediaRecord builds a MIME Media-Type (RFC 2046, TNF=0x02) NDEF Record.
func NewMediaRecord(mimeType string, data []byte) Record {
	cp := make([]byte, len(data))
	copy(cp, data)
	return Record{
		TNF:     TNFMedia,
		Type:    []byte(mimeType),
		Payload: cp,
	}
}

// NewExternalRecord builds an NFC Forum External Type (TNF=0x04, e.g. "si-go.dev:sensor") Record.
func NewExternalRecord(domainType string, data []byte) Record {
	cp := make([]byte, len(data))
	copy(cp, data)
	return Record{
		TNF:     TNFExternal,
		Type:    []byte(domainType),
		Payload: cp,
	}
}

// EncodeMessage serializes one or more NDEF Records into dst without heap allocations,
// returning the number of bytes written.
func EncodeMessage(records []Record, dst []byte) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	off := 0
	for i, r := range records {
		if len(r.Type) > 255 || len(r.ID) > 255 {
			return 0, ErrMalformedNDEF
		}
		short := len(r.Payload) <= 255
		hasID := len(r.ID) > 0

		hdrLen := 2 // Header + TypeLength
		if short {
			hdrLen += 1
		} else {
			hdrLen += 4
		}
		if hasID {
			hdrLen += 1
		}
		recLen := hdrLen + len(r.Type) + len(r.ID) + len(r.Payload)
		if off+recLen > len(dst) {
			return 0, ErrBufferTooSmall
		}

		hdr := r.TNF & 0x07
		if i == 0 {
			hdr |= ndefFlagMB
		}
		if i == len(records)-1 {
			hdr |= ndefFlagME
		}
		if short {
			hdr |= ndefFlagSR
		}
		if hasID {
			hdr |= ndefFlagIL
		}

		dst[off] = hdr
		dst[off+1] = byte(len(r.Type))
		p := off + 2
		if short {
			dst[p] = byte(len(r.Payload))
			p++
		} else {
			binary.BigEndian.PutUint32(dst[p:p+4], uint32(len(r.Payload)))
			p += 4
		}
		if hasID {
			dst[p] = byte(len(r.ID))
			p++
		}
		p += copy(dst[p:], r.Type)
		if hasID {
			p += copy(dst[p:], r.ID)
		}
		p += copy(dst[p:], r.Payload)
		off = p
	}
	return off, nil
}

// DecodeRecords parses an NDEF Message from src into out without allocating,
// returning the number of records decoded.
func DecodeRecords(src []byte, out []Record) (int, error) {
	if len(src) == 0 {
		return 0, nil
	}
	off := 0
	count := 0
	for off < len(src) {
		if count >= len(out) {
			return count, ErrBufferTooSmall
		}
		if off+2 > len(src) {
			return count, ErrMalformedNDEF
		}
		hdr := src[off]
		typeLen := int(src[off+1])
		p := off + 2

		var payloadLen int
		if (hdr & ndefFlagSR) != 0 {
			if p+1 > len(src) {
				return count, ErrMalformedNDEF
			}
			payloadLen = int(src[p])
			p++
		} else {
			if p+4 > len(src) {
				return count, ErrMalformedNDEF
			}
			payloadLen = int(binary.BigEndian.Uint32(src[p : p+4]))
			p += 4
		}

		idLen := 0
		if (hdr & ndefFlagIL) != 0 {
			if p+1 > len(src) {
				return count, ErrMalformedNDEF
			}
			idLen = int(src[p])
			p++
		}

		if payloadLen < 0 || p+typeLen+idLen+payloadLen > len(src) {
			return count, ErrMalformedNDEF
		}
		recType := src[p : p+typeLen]
		p += typeLen
		var recID []byte
		if idLen > 0 {
			recID = src[p : p+idLen]
			p += idLen
		}
		recPayload := src[p : p+payloadLen]
		p += payloadLen

		out[count] = Record{
			TNF:     hdr & 0x07,
			Type:    recType,
			ID:      recID,
			Payload: recPayload,
		}
		count++
		off = p
		if (hdr & ndefFlagME) != 0 {
			break
		}
	}
	return count, nil
}

// Publisher is implemented by anything that can present an NDEF message to
// an NFC reader: an emulated tag, a front end in card-emulation mode, or a
// dual-interface tag chip.
//
// SetNDEFMessage replaces the published message as a whole. A reader sees
// either the old or the new message, never a mix. It returns
// ErrBufferTooSmall if msg does not fit, and leaves the old message in place.
//
// NDEFMessage copies the message currently published (including one a
// reader wrote) into dst and returns its length. It returns
// ErrBufferTooSmall if dst is too short and ErrMalformedNDEF if the stored
// image does not hold a well-formed NDEF TLV or file.
type Publisher interface {
	SetNDEFMessage(msg []byte) error
	NDEFMessage(dst []byte) (int, error)
}
