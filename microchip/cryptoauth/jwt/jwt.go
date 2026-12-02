// Package jwt builds, signs and verifies ES256 JSON Web Tokens (JWT / JWS)
// backed by a Microchip CryptoAuthentication secure element, ported from
// cryptoauthlib's atca_jwt module (lib/jwt/atca_jwt.c).
//
// All token formatting and Base64URL encoding happen in caller-supplied byte
// slices without heap allocations.
package jwt

import (
	"encoding/base64"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal/crc"
	"pkg.si-go.dev/chip/core/hal/hash"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/atecc608"
)

// HeaderJSON is the standard JWS header emitted by Init, matching
// cryptoauthlib's g_jwt_header.
const HeaderJSON = `{"alg":"ES256","typ":"JWT"}`

// encodedDefaultHeader is Base64URL(HeaderJSON) + ".".
const encodedDefaultHeader = "eyJhbGciOiJFUzI1NiIsInR5cCI6IkpXVCJ9."

// encodedSigLen is the unpadded Base64URL length of a 64-byte P-256 (R || S) signature.
const encodedSigLen = 86

var rawURLStrict = base64.RawURLEncoding.Strict()

// Token holds state for an in-progress or finalized JWT inside a caller-owned
// buffer, corresponding to cryptoauthlib's atca_jwt_t.
type Token struct {
	buf []byte
	cur int
}

// New initializes and returns a Token backed by buf with the standard ES256
// JWT header written.
func New(buf []byte) (Token, error) {
	var t Token
	err := t.Init(buf)
	return t, err
}

// Init resets t to write a new ES256 JWT into buf, writing the Base64URL
// encoded header and trailing '.' separator (atca_jwt_init).
func (t *Token) Init(buf []byte) error {
	if t == nil || len(buf) == 0 {
		return cryptoauth.ErrBadParam
	}
	if len(buf) <= len(encodedDefaultHeader) {
		return cryptoauth.ErrSmallBuffer
	}
	t.buf = buf
	t.cur = copy(buf, encodedDefaultHeader)
	return nil
}

// InitWithHeader resets t to write a new JWT into buf using a custom raw JSON
// header object instead of HeaderJSON.
func (t *Token) InitWithHeader(buf []byte, headerJSON string) error {
	if t == nil || len(buf) == 0 || len(headerJSON) == 0 {
		return cryptoauth.ErrBadParam
	}
	encLen := base64.RawURLEncoding.EncodedLen(len(headerJSON))
	if len(buf) <= encLen+1 {
		return cryptoauth.ErrSmallBuffer
	}
	t.buf = buf
	base64.RawURLEncoding.Encode(buf[:encLen], unsafe.Slice(unsafe.StringData(headerJSON), len(headerJSON)))
	buf[encLen] = '.'
	t.cur = encLen + 1
	return nil
}

// Bytes returns the portion of the backing buffer written so far. After
// Finalize succeeds, this is the complete compact JWS token.
func (t *Token) Bytes() []byte {
	if t == nil {
		return nil
	}
	return t.buf[:t.cur]
}

// String returns the current token contents as a string view over the backing
// buffer without copying.
func (t *Token) String() string {
	b := t.Bytes()
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(&b[0], len(b))
}

// CheckPayloadStart appends '{' or ',' when needed before writing the next
// payload claim (atca_jwt_check_payload_start).
func (t *Token) CheckPayloadStart() {
	if t == nil || len(t.buf) == 0 || t.cur <= 0 || t.cur >= len(t.buf)-1 {
		return
	}
	switch t.buf[t.cur-1] {
	case '.':
		t.buf[t.cur] = '{'
		t.cur++
	case '{':
		// Already at start of object.
	default:
		t.buf[t.cur] = ','
		t.cur++
	}
}

// AddClaimString appends `"<claim>":"<value>"` to the JWT payload
// (atca_jwt_add_claim_string). As in cryptoauthlib, callers must supply
// strings that do not require JSON escaping.
func (t *Token) AddClaimString(claim, value string) error {
	if t == nil || len(t.buf) == 0 || t.cur <= 0 || len(claim) == 0 {
		return cryptoauth.ErrBadParam
	}
	prev := t.cur
	t.CheckPayloadStart()

	// `"<claim>":"<value>"` plus at least 1 byte reserved for closing '}'.
	need := 1 + len(claim) + 3 + len(value) + 1
	if t.cur == prev && t.buf[t.cur-1] != '{' {
		t.cur = prev
		return cryptoauth.ErrSmallBuffer
	}
	if t.cur+need >= len(t.buf) {
		t.cur = prev
		return cryptoauth.ErrSmallBuffer
	}

	t.buf[t.cur] = '"'
	t.cur++
	t.cur += copy(t.buf[t.cur:], claim)
	t.buf[t.cur] = '"'
	t.buf[t.cur+1] = ':'
	t.buf[t.cur+2] = '"'
	t.cur += 3
	t.cur += copy(t.buf[t.cur:], value)
	t.buf[t.cur] = '"'
	t.cur++
	return nil
}

// AddClaimNumeric appends `"<claim>":<value>` to the JWT payload
// (atca_jwt_add_claim_numeric).
func (t *Token) AddClaimNumeric(claim string, value int64) error {
	if t == nil || len(t.buf) == 0 || t.cur <= 0 || len(claim) == 0 {
		return cryptoauth.ErrBadParam
	}
	var numBuf [20]byte
	numBytes := formatInt64(numBuf[:], value)

	prev := t.cur
	t.CheckPayloadStart()

	// `"<claim>":<digits>` plus at least 1 byte reserved for closing '}'.
	need := 1 + len(claim) + 2 + len(numBytes)
	if t.cur == prev && t.buf[t.cur-1] != '{' {
		t.cur = prev
		return cryptoauth.ErrSmallBuffer
	}
	if t.cur+need >= len(t.buf) {
		t.cur = prev
		return cryptoauth.ErrSmallBuffer
	}

	t.buf[t.cur] = '"'
	t.cur++
	t.cur += copy(t.buf[t.cur:], claim)
	t.buf[t.cur] = '"'
	t.buf[t.cur+1] = ':'
	t.cur += 2
	t.cur += copy(t.buf[t.cur:], numBytes)
	return nil
}

// Finalize closes and Base64URL-encodes the claims object, hashes
// header.payload with SHA-256, signs the digest using the P-256 private key in
// slot, and appends the Base64URL-encoded signature (atca_jwt_finalize). It
// returns the completed token slice inside t's buffer.
func Finalize[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](
	t *Token,
	dev *atecc608.Device[T, C, H],
	slot uint16,
) ([]byte, error) {
	if dev == nil {
		return nil, cryptoauth.ErrBadParam
	}
	return FinalizeWith(t, func(digest [atecc608.DigestSize]byte) ([atecc608.SignatureSize]byte, error) {
		return dev.Sign(slot, digest)
	})
}

// FinalizeWith closes and encodes t, hashes the signing input with SHA-256,
// and signs the resulting digest with sign.
func FinalizeWith(
	t *Token,
	sign func(digest [atecc608.DigestSize]byte) ([atecc608.SignatureSize]byte, error),
) ([]byte, error) {
	if t == nil || sign == nil || len(t.buf) == 0 || t.cur <= 0 {
		return nil, cryptoauth.ErrBadParam
	}

	// Locate the '.' separating the encoded header from the raw JSON payload.
	payloadStart := -1
	for i := 0; i < t.cur; i++ {
		if t.buf[i] == '.' {
			payloadStart = i + 1
			break
		}
	}
	if payloadStart <= 0 {
		return nil, cryptoauth.ErrBadParam
	}

	// Ensure the JSON payload object is opened and closed.
	if t.cur == payloadStart {
		if t.cur+2 > len(t.buf) {
			return nil, cryptoauth.ErrSmallBuffer
		}
		t.buf[t.cur] = '{'
		t.buf[t.cur+1] = '}'
		t.cur += 2
	} else if t.buf[t.cur-1] != '}' {
		if t.cur+1 > len(t.buf) {
			return nil, cryptoauth.ErrSmallBuffer
		}
		t.buf[t.cur] = '}'
		t.cur++
	}

	rawLen := t.cur - payloadStart
	encLen := base64.RawURLEncoding.EncodedLen(rawLen)
	totalLen := payloadStart + encLen + 1 + encodedSigLen
	if totalLen > len(t.buf) {
		return nil, cryptoauth.ErrSmallBuffer
	}

	// Shift raw payload to the end of its encoded span so forward 3->4 byte
	// Base64URL encoding never overwrites unread input bytes.
	shiftedStart := payloadStart + encLen - rawLen
	copy(t.buf[shiftedStart:payloadStart+encLen], t.buf[payloadStart:t.cur])
	base64.RawURLEncoding.Encode(t.buf[payloadStart:payloadStart+encLen], t.buf[shiftedStart:payloadStart+encLen])
	t.cur = payloadStart + encLen

	var sha hash.Stream
	sha.Reset()
	_, _ = sha.Write(t.buf[:t.cur])
	digest := sha.Sum()

	sig, err := sign(digest)
	if err != nil {
		return nil, err
	}

	t.buf[t.cur] = '.'
	t.cur++
	base64.RawURLEncoding.Encode(t.buf[t.cur:t.cur+encodedSigLen], sig[:])
	t.cur += encodedSigLen
	return t.buf[:t.cur], nil
}

// Verify checks the ES256 signature of a compact JWT (header.payload.signature)
// against the 64-byte raw P-256 public key (X || Y) using dev
// (atca_jwt_verify). A signature mismatch returns (false, nil).
func Verify[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](
	dev *atecc608.Device[T, C, H],
	token []byte,
	pubKey [atecc608.PublicKeySize]byte,
) (bool, error) {
	if dev == nil || len(token) == 0 {
		return false, cryptoauth.ErrBadParam
	}

	dot1 := -1
	dot2 := -1
	for i, b := range token {
		if b == '.' {
			if dot1 < 0 {
				dot1 = i
			} else if dot2 < 0 {
				dot2 = i
			} else {
				return false, cryptoauth.ErrBadParam
			}
		}
	}
	if dot1 <= 0 || dot2 <= dot1+1 || dot2+1 >= len(token) {
		return false, cryptoauth.ErrBadParam
	}

	sigB64 := token[dot2+1:]
	for pads := 0; pads < 2 && len(sigB64) > 0 && sigB64[len(sigB64)-1] == '='; pads++ {
		sigB64 = sigB64[:len(sigB64)-1]
	}
	if len(sigB64) != encodedSigLen {
		return false, cryptoauth.ErrBadParam
	}

	var sig [atecc608.SignatureSize]byte
	n, err := rawURLStrict.Decode(sig[:], sigB64)
	if err != nil || n != atecc608.SignatureSize {
		return false, cryptoauth.ErrBadParam
	}

	var sha hash.Stream
	sha.Reset()
	_, _ = sha.Write(token[:dot2])
	return dev.VerifyExternal(sha.Sum(), sig, pubKey)
}

// VerifyString is like Verify for a string token without copying token bytes.
func VerifyString[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](
	dev *atecc608.Device[T, C, H],
	token string,
	pubKey [atecc608.PublicKeySize]byte,
) (bool, error) {
	if len(token) == 0 {
		return false, cryptoauth.ErrBadParam
	}
	return Verify(dev, unsafe.Slice(unsafe.StringData(token), len(token)), pubKey)
}

func formatInt64(dst []byte, v int64) []byte {
	neg := v < 0
	var u uint64
	if neg {
		u = uint64(^v) + 1
	} else {
		u = uint64(v)
	}
	i := len(dst)
	if u == 0 {
		i--
		dst[i] = '0'
	} else {
		for u > 0 {
			i--
			dst[i] = byte('0' + (u % 10))
			u /= 10
		}
	}
	if neg {
		i--
		dst[i] = '-'
	}
	return dst[i:]
}
