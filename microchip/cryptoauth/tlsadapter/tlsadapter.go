//go:build baremetal

// Package tlsadapter connects an ATECC608 to the hardware hooks of SiGo's
// crypto/tls: a hardware-backed client key (tls.Signer), ECDSA verification
// and ephemeral ECDH offload (tls.CryptoProvider), and the device RNG as the
// TLS entropy source.
//
// The adapter is generic over the device's transport, CRC and SHA-256 types
// so device calls are direct.
package tlsadapter

import (
	"crypto/tls"
	"sync"

	"pkg.si-go.dev/chip/core/hal/crc"
	"pkg.si-go.dev/chip/core/hal/hash"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/atecc608"
)

// Signer is a tls.Signer backed by a private key held in an ATECC608 slot.
type Signer[T cryptoauth.Transport, C crc.CRC, H hash.SHA256] struct {
	dev  *atecc608.Device[T, C, H]
	slot uint16
	pub  [1 + atecc608.PublicKeySize]byte
}

// NewSigner returns a tls.Signer for the P-256 private key in slot. The public
// key is computed by the device once and cached.
func NewSigner[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](dev *atecc608.Device[T, C, H], slot uint16) (*Signer[T, C, H], error) {
	pub, err := dev.PublicKey(slot)
	if err != nil {
		return nil, err
	}
	s := &Signer[T, C, H]{dev: dev, slot: slot}
	s.pub[0] = 0x04 // Uncompressed SEC1 point.
	copy(s.pub[1:], pub[:])
	return s, nil
}

// Algorithm implements tls.Signer.
func (s *Signer[T, C, H]) Algorithm() tls.KeyAlgorithm { return tls.KeyAlgorithmECDSAP256 }

// PublicKey implements tls.Signer. It returns the 65-byte uncompressed key.
func (s *Signer[T, C, H]) PublicKey() ([]byte, error) { return s.pub[:], nil }

// SignHash implements tls.Signer, signing a 32-byte SHA-256 digest.
func (s *Signer[T, C, H]) SignHash(digest []byte) ([]byte, error) {
	if len(digest) != atecc608.DigestSize {
		return nil, cryptoauth.ErrBadParam
	}
	var d [atecc608.DigestSize]byte
	copy(d[:], digest)
	sig, err := s.dev.Sign(s.slot, d)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(sig))
	copy(out, sig[:])
	return out, nil
}

// ErrRNGNotReady is returned by the entropy source while the device's
// configuration zone is unlocked: in that state the RNG returns a fixed test
// pattern, which must never be used as entropy.
const ErrRNGNotReady cryptoauth.Error = "tlsadapter: ATECC608 config zone is unlocked; RNG output is a test pattern"

// EntropySource returns a function for tls.SetEntropySource that reads the
// device RNG. It fails with ErrRNGNotReady until the configuration zone is
// locked.
func EntropySource[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](dev *atecc608.Device[T, C, H]) func(dst []byte) error {
	var mu sync.Mutex
	ready := false
	return func(dst []byte) error {
		mu.Lock()
		if !ready {
			locked, err := dev.IsConfigLocked()
			if err != nil {
				mu.Unlock()
				return err
			}
			if !locked {
				mu.Unlock()
				return ErrRNGNotReady
			}
			ready = true
		}
		mu.Unlock()
		_, err := dev.Read(dst)
		return err
	}
}

// ephemeral tracks the single ephemeral ECDH key, which lives in TempKey.
type ephemeral struct {
	mu    sync.Mutex
	inUse bool
}

const ephemeralHandle uint32 = 1

// CryptoProvider returns tls.CryptoProvider hooks that offload P-256 ECDSA
// verification and ephemeral ECDH to dev.
//
// The ephemeral key is generated into TempKey, so only one ECDHE exchange can
// be in flight; a second request returns tls.ErrUnsupported, which makes the
// TLS stack fall back to software. Other users of the device must not run
// commands that overwrite TempKey (Nonce, GenDig, encrypted reads/writes)
// between key generation and agreement.
func CryptoProvider[T cryptoauth.Transport, C crc.CRC, H hash.SHA256](dev *atecc608.Device[T, C, H]) *tls.CryptoProvider {
	eph := &ephemeral{}

	return &tls.CryptoProvider{
		VerifyECDSAP256: func(pubKey, digest, sig []byte) (bool, error) {
			if len(pubKey) != 1+atecc608.PublicKeySize || pubKey[0] != 0x04 ||
				len(digest) != atecc608.DigestSize || len(sig) != atecc608.SignatureSize {
				return false, tls.ErrUnsupported
			}
			var pk [atecc608.PublicKeySize]byte
			var d [atecc608.DigestSize]byte
			var s [atecc608.SignatureSize]byte
			copy(pk[:], pubKey[1:])
			copy(d[:], digest)
			copy(s[:], sig)
			return dev.VerifyExternal(d, s, pk)
		},

		ECDHKeyGenP256: func() (uint32, [65]byte, error) {
			var pub [65]byte
			eph.mu.Lock()
			defer eph.mu.Unlock()
			if eph.inUse {
				return 0, pub, tls.ErrUnsupported
			}
			key, err := dev.GenKeyTempKey()
			if err != nil {
				return 0, pub, err
			}
			pub[0] = 0x04
			copy(pub[1:], key[:])
			eph.inUse = true
			return ephemeralHandle, pub, nil
		},

		ECDHAgreeP256: func(handle uint32, peerPubKey []byte) ([32]byte, error) {
			var shared [32]byte
			if handle != ephemeralHandle {
				return shared, cryptoauth.ErrBadParam
			}
			if len(peerPubKey) != 1+atecc608.PublicKeySize || peerPubKey[0] != 0x04 {
				return shared, cryptoauth.ErrBadParam
			}
			var pk [atecc608.PublicKeySize]byte
			copy(pk[:], peerPubKey[1:])
			return dev.ECDHTempKey(pk)
		},

		ECDHRelease: func(handle uint32) {
			if handle != ephemeralHandle {
				return
			}
			eph.mu.Lock()
			eph.inUse = false
			eph.mu.Unlock()
		},
	}
}

// SHA256Hook adapts a SHA-256 implementation to tls.CryptoProvider.SHA256.
// Use it with a hardware hash unit (for example the STM32H7 HASH processor);
// with hash.Software it is slower than Mbed TLS's built-in implementation, so
// leave the hook nil in that case.
func SHA256Hook[H hash.SHA256](h H) func(data []byte) ([32]byte, error) {
	return func(data []byte) ([32]byte, error) {
		return h.Sum256(data)
	}
}
