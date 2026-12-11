// Package nfca binds the portable NFC tag emulators
// (pkg.si-go.dev/drivers/protocol/nfc/type2 and type4) and the NDEF codec
// (protocol/nfc/ndef) to the nRF52840 13.56 MHz NFCT peripheral.
//
// The aliases and forwarders below keep existing imports of this package
// compiling; new code should import the protocol/nfc packages directly.
package nfca

import (
	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
	"pkg.si-go.dev/drivers/protocol/nfc/type2"
	"pkg.si-go.dev/drivers/protocol/nfc/type4"
)

// Deprecated: use ndef.Record, type2.Tag and type4.Tag.
type (
	Record    = ndef.Record
	Type2Tag  = type2.Tag
	Type4ATag = type4.Tag
)

// Deprecated: use the constants in protocol/nfc/ndef, type2 and type4.
const (
	TNFEmpty       = ndef.TNFEmpty
	TNFWellKnown   = ndef.TNFWellKnown
	TNFMedia       = ndef.TNFMedia
	TNFAbsoluteURI = ndef.TNFAbsoluteURI
	TNFExternal    = ndef.TNFExternal
	TNFUnknown     = ndef.TNFUnknown
	TNFUnchanged   = ndef.TNFUnchanged

	Type2TagMemorySize = type2.MemorySize
	Type2BlockSize     = type2.BlockSize
	Type2FirstDataPage = type2.FirstDataPage
	MaxType4NDEFSize   = type4.MaxNDEFSize
)

// Deprecated: use the errors in protocol/nfc/ndef. These are the same values.
var (
	ErrBufferTooSmall = ndef.ErrBufferTooSmall
	ErrMalformedNDEF  = ndef.ErrMalformedNDEF
	ErrUnsupportedRec = ndef.ErrUnsupportedRec
)

// Deprecated: use ndef.NewURIRecord.
func NewURIRecord(uri string) Record { return ndef.NewURIRecord(uri) }

// Deprecated: use ndef.DecodeURI.
func DecodeURI(r Record) (string, error) { return ndef.DecodeURI(r) }

// Deprecated: use ndef.NewTextRecord.
func NewTextRecord(lang, text string) Record { return ndef.NewTextRecord(lang, text) }

// Deprecated: use ndef.DecodeText.
func DecodeText(r Record) (lang, text string, err error) { return ndef.DecodeText(r) }

// Deprecated: use ndef.NewMediaRecord.
func NewMediaRecord(mimeType string, data []byte) Record { return ndef.NewMediaRecord(mimeType, data) }

// Deprecated: use ndef.NewExternalRecord.
func NewExternalRecord(domainType string, data []byte) Record {
	return ndef.NewExternalRecord(domainType, data)
}

// Deprecated: use ndef.EncodeMessage.
func EncodeMessage(records []Record, dst []byte) (int, error) {
	return ndef.EncodeMessage(records, dst)
}

// Deprecated: use ndef.DecodeRecords.
func DecodeRecords(src []byte, out []Record) (int, error) { return ndef.DecodeRecords(src, out) }
