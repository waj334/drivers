package jwt

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"math"
	"math/big"
	"strings"
	"testing"

	"pkg.si-go.dev/chip/core/hal/crc"
	"pkg.si-go.dev/chip/core/hal/hash"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/atecc608"
)

// Test vectors directly from cryptoauthlib test/jwt/atca_jwt_test.c.
const (
	testVectorHeader       = "eyJhbGciOiJFUzI1NiIsInR5cCI6IkpXVCJ9."
	testVectorClaimString  = `.{"Test":"Value"`
	testVectorClaimNumeric = `.{"Test":12345`
	testVectorPayload      = "eyJpYXQiOjEyMzQ1Njc4OSwiZXhwIjoyMzQ1Njc4OTAsImF1ZCI6ImF1ZGllbmNlIn0."
	testVectorSig          = "0v-QYqmt2Zc0gqVaK0IY2bRWGgTZ4S3DVF2rsZFPXVu1UM9F_ACuin0HkpqNIsjYH6IXXnzMi_xBVdY4ILOrkQ"
	testVectorInvalidSig   = "OgnwEMP1l7x67pYNgGxHAIyHZkAwRT3cbWHKCrH4Zi5fOrxXLwFUpnF_0FdPGz3WakETEeWYg79h36tZG_Q_uw"
)

var testVectorPubKey = [atecc608.PublicKeySize]byte{
	0x01, 0x31, 0x95, 0xB2, 0x30, 0x4D, 0xC7, 0x7E, 0xC0, 0x94, 0x6A, 0x02, 0xE0, 0x4E, 0xDC, 0x51,
	0xED, 0xF7, 0xE8, 0x77, 0x9D, 0x44, 0xC9, 0x2B, 0x90, 0xB8, 0xF7, 0xC3, 0x4B, 0x72, 0x9B, 0xD8,
	0x11, 0x74, 0x6E, 0x88, 0x31, 0x9A, 0xE5, 0xC9, 0xEF, 0x68, 0x34, 0x51, 0x34, 0x7F, 0xAB, 0xF9,
	0xC2, 0x2C, 0x81, 0x37, 0x8A, 0xA2, 0xF3, 0x6E, 0xB9, 0x54, 0x4C, 0x5A, 0xF9, 0x62, 0xF6, 0xED,
}

// ecdsaSim simulates an ATECC608 backed by real P-256 ECDSA so both Sign and
// VerifyExternal validate cryptographic interoperability with standard libraries.
type ecdsaSim struct {
	t      *testing.T
	config [atecc608.ConfigZoneSize]byte
	priv   [atecc608.SlotCount]*ecdsa.PrivateKey
	msgDig [32]byte
	resp   []byte
}

func newECDSASim(t *testing.T) *ecdsaSim {
	t.Helper()
	s := &ecdsaSim{t: t}
	copy(s.config[0:], []byte{0x01, 0x23, 0xAA, 0xBB, 0x00, 0x00, 0x60, 0x03, 0xCC, 0xDD, 0xEE, 0xFF, 0xEE})
	s.config[86] = 0x00
	s.config[87] = 0x00

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s.priv[0] = key
	return s
}

func (s *ecdsaSim) Wake() error  { return nil }
func (s *ecdsaSim) Idle() error  { return nil }
func (s *ecdsaSim) Sleep() error { return nil }

func (s *ecdsaSim) reply(payload ...byte) {
	p := append([]byte{byte(len(payload) + 3)}, payload...)
	c := cryptoauth.CRC16(p)
	s.resp = append(p, c[0], c[1])
}

func (s *ecdsaSim) Send(p []byte) error {
	op := cryptoauth.Opcode(p[1])
	param1 := p[2]
	param2 := uint16(p[3]) | uint16(p[4])<<8
	data := p[5 : len(p)-2]

	switch op {
	case cryptoauth.OpInfo:
		s.reply(s.config[4:8]...)
	case cryptoauth.OpRead:
		size := 4
		if param1&0x80 != 0 {
			size = 32
		}
		block := int(param2>>3) & 0x1F
		word := int(param2 & 0x07)
		off := block*32 + word*4
		s.reply(s.config[off : off+size]...)
	case cryptoauth.OpRandom:
		var r [32]byte
		_, _ = rand.Read(r[:])
		s.reply(r[:]...)
	case cryptoauth.OpNonce:
		copy(s.msgDig[:], data)
		s.reply(0x00)
	case cryptoauth.OpGenKey:
		priv := s.priv[param2]
		if priv == nil {
			s.reply(byte(cryptoauth.StatusExecutionError))
			return nil
		}
		var pub [64]byte
		priv.PublicKey.X.FillBytes(pub[:32])
		priv.PublicKey.Y.FillBytes(pub[32:])
		s.reply(pub[:]...)
	case cryptoauth.OpSign:
		priv := s.priv[param2]
		if priv == nil {
			s.reply(byte(cryptoauth.StatusExecutionError))
			return nil
		}
		r, sv, err := ecdsa.Sign(rand.Reader, priv, s.msgDig[:])
		if err != nil {
			s.t.Fatal(err)
		}
		var sig [64]byte
		r.FillBytes(sig[:32])
		sv.FillBytes(sig[32:])
		s.reply(sig[:]...)
	case cryptoauth.OpVerify:
		if len(data) != 128 {
			s.reply(byte(cryptoauth.StatusParseError))
			return nil
		}
		x := new(big.Int).SetBytes(data[64:96])
		y := new(big.Int).SetBytes(data[96:128])
		r := new(big.Int).SetBytes(data[0:32])
		sv := new(big.Int).SetBytes(data[32:64])
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
		if ecdsa.Verify(pub, s.msgDig[:], r, sv) {
			s.reply(0x00)
		} else {
			s.reply(byte(cryptoauth.StatusCheckMacVerify))
		}
	default:
		s.reply(0x00)
	}
	return nil
}

func (s *ecdsaSim) Receive(buf []byte) (int, error) {
	return copy(buf, s.resp), nil
}

func newTestDevice(t *testing.T) *atecc608.Device[*ecdsaSim, crc.Software, hash.Software] {
	t.Helper()
	sim := newECDSASim(t)
	dev, err := atecc608.New(sim, cryptoauth.SoftwareCRC(), hash.Software{})
	if err != nil {
		t.Fatal(err)
	}
	if err := dev.Initialize(); err != nil {
		t.Fatal(err)
	}
	return dev
}

func TestCheckPayloadStart(t *testing.T) {
	t.Run("period", func(t *testing.T) {
		buf := [4]byte{'.', 0, 0, 0}
		tok := Token{buf: buf[:], cur: 1}
		tok.CheckPayloadStart()
		if tok.cur != 2 || buf[1] != '{' {
			t.Fatalf("got cur=%d buf=%q", tok.cur, buf[:])
		}
	})

	t.Run("brace", func(t *testing.T) {
		buf := [4]byte{'{', 0, 0, 0}
		tok := Token{buf: buf[:], cur: 1}
		tok.CheckPayloadStart()
		if tok.cur != 1 || buf[1] != 0 {
			t.Fatalf("got cur=%d buf=%q", tok.cur, buf[:])
		}
	})

	t.Run("other", func(t *testing.T) {
		buf := [4]byte{'"', 0, 0, 0}
		tok := Token{buf: buf[:], cur: 1}
		tok.CheckPayloadStart()
		if tok.cur != 2 || buf[1] != ',' {
			t.Fatalf("got cur=%d buf=%q", tok.cur, buf[:])
		}
	})

	t.Run("invalid", func(t *testing.T) {
		var nilTok *Token
		nilTok.CheckPayloadStart()

		var empty Token
		empty.CheckPayloadStart()

		buf := [1]byte{'.'}
		tok := Token{buf: buf[:], cur: 1}
		tok.CheckPayloadStart()
		if tok.cur != 1 {
			t.Fatalf("expected cur=1, got %d", tok.cur)
		}
	})
}

func TestInitAndClaims(t *testing.T) {
	var buf [512]byte
	tok, err := New(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	if tok.String() != testVectorHeader {
		t.Fatalf("header = %q, want %q", tok.String(), testVectorHeader)
	}

	// Invalid Init params.
	var nilTok *Token
	if err := nilTok.Init(buf[:]); err != cryptoauth.ErrBadParam {
		t.Fatalf("nil token Init = %v", err)
	}
	if err := tok.Init(nil); err != cryptoauth.ErrBadParam {
		t.Fatalf("nil buf Init = %v", err)
	}
	if err := tok.Init(buf[:len(testVectorHeader)]); err != cryptoauth.ErrSmallBuffer {
		t.Fatalf("short buf Init = %v", err)
	}

	// String claim vector.
	sbuf := [64]byte{'.'}
	stok := Token{buf: sbuf[:], cur: 1}
	if err := stok.AddClaimString("Test", "Value"); err != nil {
		t.Fatal(err)
	}
	if stok.String() != testVectorClaimString {
		t.Fatalf("string claim = %q, want %q", stok.String(), testVectorClaimString)
	}

	// Numeric claim vector, plus zero and negative boundaries.
	nbuf := [128]byte{'.'}
	ntok := Token{buf: nbuf[:], cur: 1}
	if err := ntok.AddClaimNumeric("Test", 12345); err != nil {
		t.Fatal(err)
	}
	if ntok.String() != testVectorClaimNumeric {
		t.Fatalf("numeric claim = %q, want %q", ntok.String(), testVectorClaimNumeric)
	}
	if err := ntok.AddClaimNumeric("Zero", 0); err != nil {
		t.Fatal(err)
	}
	if err := ntok.AddClaimNumeric("Min", math.MinInt64); err != nil {
		t.Fatal(err)
	}
	want := `.{"Test":12345,"Zero":0,"Min":-9223372036854775808`
	if ntok.String() != want {
		t.Fatalf("extended numeric claims = %q, want %q", ntok.String(), want)
	}
}

func TestCryptoAuthLibVectorsVerify(t *testing.T) {
	dev := newTestDevice(t)

	validToken := testVectorHeader + testVectorPayload + testVectorSig
	ok, err := VerifyString(dev, validToken, testVectorPubKey)
	if err != nil || !ok {
		t.Fatalf("VerifyString(valid) = (%v, %v), want (true, nil)", ok, err)
	}

	// Optional '=' padding on the 64-byte signature must also verify.
	ok, err = VerifyString(dev, validToken+"==", testVectorPubKey)
	if err != nil || !ok {
		t.Fatalf("VerifyString(padded) = (%v, %v), want (true, nil)", ok, err)
	}

	invalidToken := testVectorHeader + testVectorPayload + testVectorInvalidSig
	ok, err = VerifyString(dev, invalidToken, testVectorPubKey)
	if err != nil || ok {
		t.Fatalf("VerifyString(invalid) = (%v, %v), want (false, nil)", ok, err)
	}

	// Non-zero trailing pad bits in the 86th character ('Q'=16=0b010000 -> 'R'=17=0b010001) must fail.
	nonCanonicalSig := testVectorSig[:len(testVectorSig)-1] + "R"
	if _, err := VerifyString(dev, testVectorHeader+testVectorPayload+nonCanonicalSig, testVectorPubKey); err != cryptoauth.ErrBadParam {
		t.Fatalf("VerifyString(non-canonical pad bits) err = %v, want ErrBadParam", err)
	}

	// Embedded newline or oversized signature must fail with ErrBadParam.
	newlineSig := testVectorSig[:len(testVectorSig)-1] + "\n"
	if _, err := VerifyString(dev, testVectorHeader+testVectorPayload+newlineSig, testVectorPubKey); err != cryptoauth.ErrBadParam {
		t.Fatalf("VerifyString(embedded newline) err = %v, want ErrBadParam", err)
	}
	if _, err := VerifyString(dev, validToken+"AAAA", testVectorPubKey); err != cryptoauth.ErrBadParam {
		t.Fatalf("VerifyString(oversized sig) err = %v, want ErrBadParam", err)
	}
}

func TestFinalizeAndVerifyRoundTrip(t *testing.T) {
	dev := newTestDevice(t)

	var buf [512]byte
	var tok Token
	if err := tok.Init(buf[:]); err != nil {
		t.Fatal(err)
	}
	if err := tok.AddClaimNumeric("iat", 123456789); err != nil {
		t.Fatal(err)
	}
	if err := tok.AddClaimNumeric("exp", 234567890); err != nil {
		t.Fatal(err)
	}
	if err := tok.AddClaimString("aud", "audience"); err != nil {
		t.Fatal(err)
	}

	out, err := Finalize(&tok, dev, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := testVectorHeader + testVectorPayload
	if !strings.HasPrefix(string(out), wantPrefix) {
		t.Fatalf("signed token prefix = %q, want prefix %q", string(out), wantPrefix)
	}

	pubKey, err := dev.PublicKey(0)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := Verify(dev, out, pubKey)
	if err != nil || !ok {
		t.Fatalf("Verify(roundtrip) = (%v, %v), want (true, nil)", ok, err)
	}

	// Also verify independently with Go's standard crypto/ecdsa + base64.RawURLEncoding.
	parts := strings.Split(string(out), ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT parts, got %d", len(parts))
	}
	rawSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(rawSig) != 64 {
		t.Fatalf("stdlib base64 decode sig: len=%d err=%v", len(rawSig), err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	stdPub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(pubKey[:32]),
		Y:     new(big.Int).SetBytes(pubKey[32:]),
	}
	if !ecdsa.Verify(stdPub, sum[:], new(big.Int).SetBytes(rawSig[:32]), new(big.Int).SetBytes(rawSig[32:])) {
		t.Fatal("stdlib ecdsa.Verify rejected finalized token")
	}
}

func TestExactFitAndBufferLimits(t *testing.T) {
	// Test exact-fit buffer sizing across payload lengths 0 mod 3, 1 mod 3, 2 mod 3.
	for _, aud := range []string{"a", "ab", "abc", "longer-audience-claim-value-for-inplace-shift"} {
		var probe [512]byte
		var ptok Token
		if err := ptok.Init(probe[:]); err != nil {
			t.Fatal(err)
		}
		if err := ptok.AddClaimString("aud", aud); err != nil {
			t.Fatal(err)
		}
		full, err := FinalizeWith(&ptok, func([32]byte) ([64]byte, error) {
			var sig [64]byte
			for i := range sig {
				sig[i] = byte(i)
			}
			return sig, nil
		})
		if err != nil {
			t.Fatal(err)
		}

		// Exact buffer length must succeed; 1 byte smaller must fail with ErrSmallBuffer.
		exact := make([]byte, len(full))
		var etok Token
		if err := etok.Init(exact); err != nil {
			t.Fatal(err)
		}
		if err := etok.AddClaimString("aud", aud); err != nil {
			t.Fatal(err)
		}
		got, err := FinalizeWith(&etok, func([32]byte) ([64]byte, error) {
			var sig [64]byte
			for i := range sig {
				sig[i] = byte(i)
			}
			return sig, nil
		})
		if err != nil || !bytes.Equal(got, full) {
			t.Fatalf("exact fit len=%d failed: err=%v", len(full), err)
		}

		short := make([]byte, len(full)-1)
		var stok Token
		if err := stok.Init(short); err != nil {
			t.Fatal(err)
		}
		if err := stok.AddClaimString("aud", aud); err != nil {
			t.Fatal(err)
		}
		if _, err := FinalizeWith(&stok, func([32]byte) ([64]byte, error) {
			return [64]byte{}, nil
		}); err != cryptoauth.ErrSmallBuffer {
			t.Fatalf("short buffer len=%d: got %v, want ErrSmallBuffer", len(short), err)
		}
	}
}

func TestZeroAllocations(t *testing.T) {
	var buf [256]byte
	var fixedSig [64]byte
	signFn := func([32]byte) ([64]byte, error) { return fixedSig, nil }
	const customHdr = `{"alg":"ES256","typ":"JWT","kid":"0"}`

	allocs := testing.AllocsPerRun(100, func() {
		var tok Token
		if err := tok.InitWithHeader(buf[:], customHdr); err != nil {
			t.Fatal(err)
		}
		if err := tok.AddClaimString("sub", "0123badfc92d6306ee"); err != nil {
			t.Fatal(err)
		}
		if err := tok.AddClaimNumeric("iat", 1764600000); err != nil {
			t.Fatal(err)
		}
		if err := tok.AddClaimNumeric("exp", 1764603600); err != nil {
			t.Fatal(err)
		}
		if _, err := FinalizeWith(&tok, signFn); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocations, got %v", allocs)
	}
}
