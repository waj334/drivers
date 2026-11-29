package host

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"pkg.si-go.dev/chip/core/hal/hash"
)

var sw hash.Software

func pattern(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = seed + byte(i*7)
	}
	return b
}

func TestNonceRandom(t *testing.T) {
	randOut := pattern(32, 1)
	numIn := pattern(20, 2)

	var tk TempKey
	if err := Nonce(sw, &tk, NonceModeSeedUpdate, 0, numIn, randOut); err != nil {
		t.Fatal(err)
	}

	// Datasheet: SHA-256(RandOut || NumIn || Opcode || Mode || 0x00).
	msg := append(append(append([]byte{}, randOut...), numIn...), 0x16, 0x00, 0x00)
	want := sha256.Sum256(msg)
	if !bytes.Equal(tk.Value[:32], want[:]) || !tk.Valid || tk.SourceFlag != 0 {
		t.Fatalf("TempKey = %x valid=%v", tk.Value[:32], tk.Valid)
	}
}

func TestNoncePassthrough(t *testing.T) {
	in := pattern(32, 9)
	var tk TempKey
	if err := Nonce(sw, &tk, NonceModePassthrough, 0, in, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tk.Value[:32], in) || tk.SourceFlag != 1 || !tk.Valid {
		t.Fatal("pass-through TempKey mismatch")
	}

	// Message digest buffer target leaves TempKey invalid.
	if err := Nonce(sw, &tk, NonceModePassthrough|0x40, 0, in, nil); err != nil {
		t.Fatal(err)
	}
	if tk.Valid {
		t.Fatal("MsgDigBuf target must invalidate TempKey")
	}
}

func TestGenDigData(t *testing.T) {
	var serial [SerialSize]byte
	copy(serial[:], pattern(9, 0x40))
	key := pattern(32, 0x55)
	other := []byte{0x15, 0x02, 0x04, 0x00}

	var tk TempKey
	copy(tk.Value[:], pattern(32, 0x33))
	before := append([]byte{}, tk.Value[:32]...)

	err := GenDig(sw, &tk, &GenDigParams{
		Zone:        GenDigZoneData,
		KeyID:       4,
		StoredValue: key,
		OtherData:   other,
		Serial:      serial,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Key || opcode || zone || keyID LSB || keyID MSB || SN[8] || SN[0] || SN[1] || 25 zeros || TempKey
	msg := append([]byte{}, key...)
	msg = append(msg, 0x15, 0x02, 0x04, 0x00, serial[8], serial[0], serial[1])
	msg = append(msg, make([]byte, 25)...)
	msg = append(msg, before...)
	want := sha256.Sum256(msg)

	if !bytes.Equal(tk.Value[:32], want[:]) {
		t.Fatalf("GenDig = %x, want %x", tk.Value[:32], want)
	}
	if !tk.GenDigData || tk.KeyID != 4 || !tk.Valid {
		t.Fatal("GenDig flags not updated")
	}
}

func TestWriteMAC(t *testing.T) {
	var serial [SerialSize]byte
	copy(serial[:], pattern(9, 0x10))
	var plain [32]byte
	copy(plain[:], pattern(32, 0x20))

	var tk TempKey
	copy(tk.Value[:], pattern(32, 0x30))
	tk.Valid = true

	cipher, mac, err := WriteMAC(sw, &tk, 0x82, 0x0028, serial, plain)
	if err != nil {
		t.Fatal(err)
	}
	for i := range plain {
		if cipher[i] != plain[i]^tk.Value[i] {
			t.Fatal("ciphertext is not plain XOR TempKey")
		}
	}

	msg := append([]byte{}, tk.Value[:32]...)
	msg = append(msg, 0x12, 0x82, 0x28, 0x00, serial[8], serial[0], serial[1])
	msg = append(msg, make([]byte, 25)...)
	msg = append(msg, plain[:]...)
	want := sha256.Sum256(msg)
	if mac != want {
		t.Fatalf("MAC = %x, want %x", mac, want)
	}

	tk.Valid = false
	if _, _, err = WriteMAC(sw, &tk, 0x82, 0, serial, plain); err != ErrTempKeyInvalid {
		t.Fatalf("invalid TempKey: err = %v", err)
	}
}

func TestPrivWriteMAC(t *testing.T) {
	var serial [SerialSize]byte
	copy(serial[:], pattern(9, 0x11))
	var plain [36]byte
	copy(plain[4:], pattern(32, 0x22))

	var tk TempKey
	copy(tk.Value[:], pattern(32, 0x44))
	tk.Valid = true

	cipher, mac, err := PrivWriteMAC(sw, &tk, 0x40, 3, serial, plain)
	if err != nil {
		t.Fatal(err)
	}
	session2 := sha256.Sum256(tk.Value[:32])
	for i := 0; i < 36; i++ {
		k := tk.Value[i%32]
		if i >= 32 {
			k = session2[i-32]
		}
		if cipher[i] != plain[i]^k {
			t.Fatalf("cipher byte %d wrong", i)
		}
	}

	msg := append([]byte{}, tk.Value[:32]...)
	msg = append(msg, 0x46, 0x40, 0x03, 0x00, serial[8], serial[0], serial[1])
	msg = append(msg, make([]byte, 21)...)
	msg = append(msg, plain[:]...)
	if want := sha256.Sum256(msg); mac != want {
		t.Fatalf("MAC = %x, want %x", mac, want)
	}
}

func TestIODecrypt(t *testing.T) {
	var ioKey [32]byte
	copy(ioKey[:], pattern(32, 0x77))
	nonce := pattern(32, 0x88)
	plain := pattern(64, 0x99)

	data := append([]byte{}, plain...)
	// Encrypt as the device does: XOR with SHA-256(IOKey || nonce block).
	for b := 0; b < 2; b++ {
		k := sha256.Sum256(append(append([]byte{}, ioKey[:]...), nonce[16*b:16*b+16]...))
		for i := 0; i < 32; i++ {
			data[32*b+i] ^= k[i]
		}
	}

	if err := IODecrypt(sw, ioKey, nonce, data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, plain) {
		t.Fatal("IODecrypt did not recover plaintext")
	}

	if err := IODecrypt(sw, ioKey, nonce, make([]byte, 31)); err != ErrBadParam {
		t.Fatal("expected ErrBadParam for unaligned data")
	}
}
