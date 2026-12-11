package ndef

import (
	"bytes"
	"testing"
)

func TestNDEFMultiRecordCodec(t *testing.T) {
	in := []Record{
		NewURIRecord("https://si-go.dev/nrf52840"),
		NewTextRecord("en", "Seeed XIAO nRF52840 Sense"),
		NewMediaRecord("application/octet-stream", []byte{0xDE, 0xAD, 0xBE, 0xEF}),
	}

	var wire [256]byte
	n, err := EncodeMessage(in, wire[:])
	if err != nil {
		t.Fatalf("EncodeMessage: %v", err)
	}

	var out [4]Record
	cnt, err := DecodeRecords(wire[:n], out[:])
	if err != nil || cnt != 3 {
		t.Fatalf("DecodeRecords: cnt=%d err=%v", cnt, err)
	}

	uri, err := DecodeURI(out[0])
	if err != nil || uri != "https://si-go.dev/nrf52840" {
		t.Fatalf("DecodeURI = %q, err=%v", uri, err)
	}
	lang, txt, err := DecodeText(out[1])
	if err != nil || lang != "en" || txt != "Seeed XIAO nRF52840 Sense" {
		t.Fatalf("DecodeText = (%q, %q), err=%v", lang, txt, err)
	}
	if string(out[2].Type) != "application/octet-stream" || !bytes.Equal(out[2].Payload, []byte{0xDE, 0xAD, 0xBE, 0xEF}) {
		t.Fatalf("Media record mismatch: %+v", out[2])
	}
}
