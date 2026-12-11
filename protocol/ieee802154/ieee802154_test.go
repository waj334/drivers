package ieee802154

import (
	"bytes"
	"testing"

	"pkg.si-go.dev/chip/core/hal/aes"
)

func TestChannelFrequencyAndFrameCodec(t *testing.T) {
	if f, err := ChannelFrequencyMHz(11); err != nil || f != 2405 {
		t.Fatalf("ch 11 = %d, err=%v", f, err)
	}
	if f, err := ChannelFrequencyMHz(26); err != nil || f != 2480 {
		t.Fatalf("ch 26 = %d, err=%v", f, err)
	}
	if _, err := ChannelFrequencyMHz(27); err != ErrInvalidChannel {
		t.Fatalf("expected ErrInvalidChannel, got %v", err)
	}

	in := Frame{
		Type:             FrameData,
		AckRequest:       true,
		PANIDCompression: true,
		Version:          1,
		Seq:              0x42,
		DstMode:          AddrShort,
		DstPANID:         0xCAFE,
		DstShort:         0x1234,
		SrcMode:          AddrExtended,
		SrcPANID:         0xCAFE,
		SrcExt:           [8]byte{0xF6, 0xCE, 0x36, 0x01, 0x02, 0x03, 0x04, 0x05},
		Payload:          []byte("SiGo-802.15.4"),
	}

	var wire [MaxMACFrameLen]byte
	n, err := EncodeFrame(&in, wire[:])
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}

	var out Frame
	if _, err := DecodeFrame(wire[:n], &out); err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if out.Seq != 0x42 || out.DstPANID != 0xCAFE || out.SrcPANID != 0xCAFE ||
		out.DstShort != 0x1234 || out.SrcExt != in.SrcExt || !bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("decoded frame mismatch: %+v", out)
	}
}

func TestIEEE802154CCMStarSecurityLevels(t *testing.T) {
	var key [16]byte
	for i := range key {
		key[i] = byte(0xA0 + i)
	}
	srcExt := [8]byte{0xAC, 0xDE, 0x48, 0x00, 0x00, 0x00, 0x00, 0x01}

	for _, lvl := range []SecurityLevel{SecMIC32, SecMIC64, SecEnc, SecEncMIC32, SecEncMIC64} {
		in := Frame{
			Type:            FrameData,
			SecurityEnabled: true,
			AckRequest:      true,
			Version:         1,
			Seq:             9,
			DstMode:         AddrShort,
			DstPANID:        0xBEEF,
			DstShort:        0x0001,
			SrcMode:         AddrExtended,
			SrcPANID:        0xBEEF,
			SrcExt:          srcExt,
			AuxSec: AuxSecurityHeader{
				Level:        lvl,
				KeyIDMode:    KeyIDIndex,
				FrameCounter: 0x00000102,
				KeyIndex:     1,
			},
			Payload: []byte("Thread/Zigbee secured payload"),
		}

		var wire [MaxMACFrameLen]byte
		n, err := EncodeSecuredFrame(aes.Software{}, &in, key, srcExt, wire[:])
		if err != nil {
			t.Fatalf("level %d EncodeSecuredFrame: %v", lvl, err)
		}

		var out Frame
		if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != nil {
			t.Fatalf("level %d DecodeSecuredFrame: %v", lvl, err)
		}
		if !bytes.Equal(out.Payload, in.Payload) {
			t.Fatalf("level %d payload mismatch: %q vs %q", lvl, out.Payload, in.Payload)
		}

		// Tamper test for authenticated modes.
		if lvl != SecEnc {
			wire[n-1] ^= 0x01
			if err := DecodeSecuredFrame(aes.Software{}, wire[:n], key, [8]byte{}, &out); err != ErrSecurityFailed {
				t.Fatalf("level %d expected ErrSecurityFailed on tamper, got %v", lvl, err)
			}
		}
	}
}
