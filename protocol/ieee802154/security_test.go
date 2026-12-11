package ieee802154

import (
	"bytes"
	"errors"
	"testing"

	"pkg.si-go.dev/chip/core/hal/aes"
)

// countingBlock counts block encryptions and can fail after a set number.
type countingBlock struct {
	calls  int
	failAt int // fail on this call number (1-based); 0 never fails
}

var errInjected = errors.New("injected engine failure")

func (c *countingBlock) EncryptBlock(key, plain [16]byte) ([16]byte, error) {
	c.calls++
	if c.calls == c.failAt {
		return [16]byte{}, errInjected
	}
	return aes.Software{}.EncryptBlock(key, plain)
}

func securedTestFrame(lvl SecurityLevel, payload []byte) Frame {
	return Frame{
		Type: FrameData, AckRequest: true, Version: 1, Seq: 3,
		DstMode: AddrShort, DstPANID: 0xBEEF, DstShort: 0x0001,
		SrcMode: AddrExtended, SrcPANID: 0xBEEF, SrcExt: [8]byte{0xAC, 0xDE, 0x48, 0, 0, 0, 0, 1},
		AuxSec:  AuxSecurityHeader{Level: lvl, KeyIDMode: KeyIDIndex, FrameCounter: 77, KeyIndex: 1},
		Payload: payload,
	}
}

func TestSecuredLevelMatrix(t *testing.T) {
	key := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	payload := []byte("level matrix payload")
	for lvl := SecMIC32; lvl <= SecEncMIC128; lvl++ {
		in := securedTestFrame(lvl, payload)
		var wire [MaxMACFrameLen]byte
		n, err := EncodeSecuredFrame(aes.Software{}, &in, key, in.SrcExt, wire[:])
		if err != nil {
			t.Fatalf("level %d encode: %v", lvl, err)
		}
		tag, encrypted := securityParams(lvl)
		if body := wire[n-len(payload)-tag : n-tag]; encrypted == bytes.Equal(body, payload) {
			t.Fatalf("level %d: encrypted=%v but payload clear=%v", lvl, encrypted, bytes.Equal(body, payload))
		}
		var out Frame
		if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != nil || !bytes.Equal(out.Payload, payload) {
			t.Fatalf("level %d decode: %v %q", lvl, err, out.Payload)
		}
		if tag > 0 {
			wire[n-1] ^= 0x80
			if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != ErrSecurityFailed {
				t.Fatalf("level %d invalid MIC: %v", lvl, err)
			}
		}
	}
}

func TestSecuredMACCommandKeepsCommandIDInAAD(t *testing.T) {
	key := [16]byte{9}
	in := securedTestFrame(SecEncMIC64, []byte{CmdDataRequest, 0xAA, 0xBB})
	in.Type = FrameMACCommand
	var wire [MaxMACFrameLen]byte
	n, err := EncodeSecuredFrame(aes.Software{}, &in, key, in.SrcExt, wire[:])
	if err != nil {
		t.Fatal(err)
	}
	var out Frame
	hdr, _ := DecodeFrame(wire[:n], &out)
	if wire[hdr] != CmdDataRequest {
		t.Fatalf("command ID not sent in the clear: %x", wire[hdr])
	}
	if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != nil || !bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("decode: %v %x", err, out.Payload)
	}
	// The command ID is authenticated: changing it must fail.
	wire[hdr] = CmdBeaconRequest
	if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != ErrSecurityFailed {
		t.Fatalf("tampered command ID: %v", err)
	}
}

func TestSecuredFrameSizeBoundary(t *testing.T) {
	key := [16]byte{3}
	probe := securedTestFrame(SecEncMIC32, nil)
	var hdr [MaxMACFrameLen]byte
	hdrLen, err := EncodeHeader(&Frame{
		Type: probe.Type, SecurityEnabled: true, AckRequest: probe.AckRequest, Version: probe.Version,
		DstMode: probe.DstMode, DstPANID: probe.DstPANID, DstShort: probe.DstShort,
		SrcMode: probe.SrcMode, SrcPANID: probe.SrcPANID, SrcExt: probe.SrcExt, AuxSec: probe.AuxSec,
	}, hdr[:])
	if err != nil {
		t.Fatal(err)
	}
	fits := MaxMACFrameLen - hdrLen - 4
	var wire [MaxMACFrameLen]byte
	in := securedTestFrame(SecEncMIC32, make([]byte, fits))
	n, err := EncodeSecuredFrame(aes.Software{}, &in, key, in.SrcExt, wire[:])
	if err != nil || n != MaxMACFrameLen {
		t.Fatalf("boundary frame: n=%d err=%v", n, err)
	}
	var out Frame
	if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != nil || len(out.Payload) != fits {
		t.Fatalf("boundary decode: %v len=%d", err, len(out.Payload))
	}
	in = securedTestFrame(SecEncMIC32, make([]byte, fits+1))
	if _, err := EncodeSecuredFrame(aes.Software{}, &in, key, in.SrcExt, wire[:]); err != ErrFrameTooLarge {
		t.Fatalf("oversize frame: %v", err)
	}
}

func TestSecuredBlockUsageAndFaults(t *testing.T) {
	key := [16]byte{4}
	payload := make([]byte, 40) // 3 blocks
	in := securedTestFrame(SecEncMIC32, payload)
	var wire [MaxMACFrameLen]byte
	cb := &countingBlock{}
	n, err := EncodeSecuredFrame(cb, &in, key, in.SrcExt, wire[:])
	if err != nil {
		t.Fatal(err)
	}
	// CBC-MAC: B0 + AAD blocks + 3 payload blocks; CTR: 3 keystream + S0.
	if cb.calls < 3+3+1+1 {
		t.Fatalf("only %d block encryptions", cb.calls)
	}
	total := cb.calls
	for fail := 1; fail <= total; fail++ {
		if _, err := EncodeSecuredFrame(&countingBlock{failAt: fail}, &in, key, in.SrcExt, wire[:]); err != errInjected {
			t.Fatalf("encode with failure at block %d: %v", fail, err)
		}
		var out Frame
		if err := DecodeSecuredFrame(&countingBlock{failAt: fail}, wire[:n], key, [8]byte{}, &out); err != errInjected {
			t.Fatalf("decode with failure at block %d: %v", fail, err)
		}
	}
}
