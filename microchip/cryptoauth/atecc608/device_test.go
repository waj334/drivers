package atecc608

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"pkg.si-go.dev/chip/core/hal/crc"
	"pkg.si-go.dev/chip/core/hal/hash"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
	"pkg.si-go.dev/drivers/microchip/cryptoauth/host"
)

var sw hash.Software

// simDevice is a minimal ATECC608 simulator implementing cryptoauth.Transport.
type simDevice struct {
	t        *testing.T
	config   [ConfigZoneSize]byte
	slots    [SlotCount][416]byte
	cmds     []cryptoauth.Command
	resp     []byte
	msgDig   [32]byte
	tempKey  host.TempKey
	randOut  [32]byte
	sig      [64]byte
	pubKey   [64]byte
	sha      *hash.Stream
	writes   []uint16 // Addresses of Write commands.
	clearECD bool
}

func newSim(t *testing.T) *simDevice {
	s := &simDevice{t: t}
	copy(s.config[0:], []byte{0x01, 0x23, 0xAA, 0xBB, 0x00, 0x00, 0x60, 0x03, 0xCC, 0xDD, 0xEE, 0xFF, 0xEE})
	s.config[offsetChipMode] = cryptoauth.ClockDividerM1 | 0x01
	s.config[offsetLockValue] = 0x55
	s.config[offsetLockConfig] = 0x00
	s.config[offsetSlotLocked] = 0xFB // Slot 2 locked.
	s.config[offsetSlotLocked+1] = 0xFF
	for i := range s.randOut {
		s.randOut[i] = byte(0xA0 + i)
	}
	for i := range s.sig {
		s.sig[i] = byte(i)
		s.pubKey[i] = byte(0x80 + i)
	}
	return s
}

func (s *simDevice) Wake() error  { return nil }
func (s *simDevice) Idle() error  { return nil }
func (s *simDevice) Sleep() error { return nil }

func (s *simDevice) reply(payload ...byte) {
	p := append([]byte{byte(len(payload) + 3)}, payload...)
	c := cryptoauth.CRC16(p)
	s.resp = append(p, c[0], c[1])
}

func (s *simDevice) Send(p []byte) error {
	if int(p[0]) != len(p) {
		s.t.Fatalf("count byte %d != packet length %d", p[0], len(p))
	}
	if c := cryptoauth.CRC16(p[:len(p)-2]); c[0] != p[len(p)-2] || c[1] != p[len(p)-1] {
		s.t.Fatal("bad command CRC")
	}
	cmd := cryptoauth.Command{
		Opcode: cryptoauth.Opcode(p[1]),
		Param1: p[2],
		Param2: uint16(p[3]) | uint16(p[4])<<8,
		Data:   append([]byte{}, p[5:len(p)-2]...),
	}
	s.cmds = append(s.cmds, cmd)

	switch cmd.Opcode {
	case cryptoauth.OpInfo:
		s.reply(s.config[4:8]...)
	case cryptoauth.OpRead:
		size := 4
		if cmd.Param1&0x80 != 0 {
			size = 32
		}
		block := int(cmd.Param2>>3) & 0x1F
		word := int(cmd.Param2 & 0x07)
		switch cmd.Param1 & 0x03 {
		case 0:
			off := block*32 + word*4
			s.reply(s.config[off : off+size]...)
		case 2:
			slot := int(cmd.Param2>>3) & 0x0F
			block = int(cmd.Param2 >> 8)
			off := block*32 + word*4
			data := append([]byte{}, s.slots[slot][off:off+size]...)
			if size == 32 && s.tempKey.Valid && s.tempKey.GenDigData {
				// Encrypted read: XOR with TempKey.
				for i := range data {
					data[i] ^= s.tempKey.Value[i]
				}
			}
			s.reply(data...)
		}
	case cryptoauth.OpWrite:
		s.writes = append(s.writes, cmd.Param2)
		s.reply(0x00)
	case cryptoauth.OpRandom:
		s.reply(s.randOut[:]...)
	case cryptoauth.OpNonce:
		if cmd.Param1&0x03 == NonceModePassthrough {
			if cmd.Param1&0xC0 == NonceTargetMsgDigBuf {
				copy(s.msgDig[:], cmd.Data)
			}
			s.reply(0x00)
		} else {
			_ = host.Nonce(sw, &s.tempKey, cmd.Param1, cmd.Param2, cmd.Data, s.randOut[:])
			s.reply(s.randOut[:]...)
		}
	case cryptoauth.OpGenDig:
		var serial [9]byte
		copy(serial[0:4], s.config[0:4])
		copy(serial[4:9], s.config[8:13])
		_ = host.GenDig(sw, &s.tempKey, &host.GenDigParams{
			Zone: cmd.Param1, KeyID: cmd.Param2, StoredValue: s.slots[cmd.Param2][:32],
			OtherData: cmd.Data, Serial: serial,
		})
		s.reply(0x00)
	case cryptoauth.OpSign:
		s.reply(s.sig[:]...)
	case cryptoauth.OpVerify:
		if bytes.Equal(cmd.Data[:64], s.sig[:]) {
			s.reply(0x00)
		} else {
			s.reply(byte(cryptoauth.StatusCheckMacVerify))
		}
	case cryptoauth.OpGenKey:
		s.reply(s.pubKey[:]...)
	case cryptoauth.OpECDH:
		if s.clearECD {
			s.reply(bytes.Repeat([]byte{0x5A}, 32)...)
		} else {
			s.reply(0x00)
		}
	case cryptoauth.OpSHA:
		switch cmd.Param1 & 0x07 {
		case 0x00, 0x04:
			s.sha = hash.NewStream()
			s.reply(0x00)
		case 0x01:
			_, _ = s.sha.Write(cmd.Data)
			s.reply(0x00)
		case 0x02:
			_, _ = s.sha.Write(cmd.Data)
			d := s.sha.Sum()
			s.reply(d[:]...)
		}
	case cryptoauth.OpCounter:
		s.reply(0x2A, 0x00, 0x00, 0x00)
	default:
		s.reply(0x00)
	}
	return nil
}

func (s *simDevice) Receive(buf []byte) (int, error) {
	return copy(buf, s.resp), nil
}

func newDevice(t *testing.T, sim *simDevice) *Device[*simDevice, crc.Software, hash.Software] {
	t.Helper()
	d, err := New(sim, cryptoauth.SoftwareCRC(), sw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func initDevice(t *testing.T) (*Device[*simDevice, crc.Software, hash.Software], *simDevice) {
	sim := newSim(t)
	d := newDevice(t, sim)
	if err := d.Initialize(); err != nil {
		t.Fatal(err)
	}
	return d, sim
}

func TestInitialize(t *testing.T) {
	d, _ := initDevice(t)
	if d.SerialNumber() != [9]byte{0x01, 0x23, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF, 0xEE} {
		t.Fatalf("serial = %x", d.SerialNumber())
	}
	if d.Revision()[2] != 0x60 {
		t.Fatal("revision")
	}

	sim := newSim(t)
	sim.config[6] = 0x50 // ATECC508A
	if err := newDevice(t, sim).Initialize(); err != cryptoauth.ErrWrongDevice {
		t.Fatalf("wrong device: %v", err)
	}
}

func TestLockStatus(t *testing.T) {
	d, _ := initDevice(t)
	if locked, _ := d.IsConfigLocked(); !locked {
		t.Fatal("config should be locked")
	}
	if locked, _ := d.IsDataLocked(); locked {
		t.Fatal("data should be unlocked")
	}
	if locked, _ := d.IsSlotLocked(2); !locked {
		t.Fatal("slot 2 should be locked")
	}
	if locked, _ := d.IsSlotLocked(3); locked {
		t.Fatal("slot 3 should be unlocked")
	}
}

func TestReadConfigZone(t *testing.T) {
	d, sim := initDevice(t)
	sim.cmds = nil
	cfg, err := d.ReadConfigZone()
	if err != nil {
		t.Fatal(err)
	}
	if cfg != sim.config {
		t.Fatal("config zone mismatch")
	}
	if len(sim.cmds) != 4 {
		t.Fatalf("config read used %d commands, want 4 block reads", len(sim.cmds))
	}
}

func TestReadBytesSlotTail(t *testing.T) {
	d, sim := initDevice(t)
	for i := 0; i < 36; i++ {
		sim.slots[0][i] = byte(i)
	}
	sim.cmds = nil
	var out [36]byte
	if err := d.ReadBytes(cryptoauth.ZoneData, 0, 0, out[:]); err != nil {
		t.Fatal(err)
	}
	for i := range out {
		if out[i] != byte(i) {
			t.Fatalf("byte %d = %d", i, out[i])
		}
	}
	// One block read plus one word read for the 4-byte tail of a 36-byte slot.
	if len(sim.cmds) != 2 || sim.cmds[0].Param1&0x80 == 0 || sim.cmds[1].Param1&0x80 != 0 {
		t.Fatalf("reads = %+v", sim.cmds)
	}
}

func TestWriteConfigSkipsLockWord(t *testing.T) {
	d, sim := initDevice(t)
	sim.writes = nil
	var cfg [ConfigZoneSize]byte
	if err := d.WriteConfigZone(cfg); err != nil {
		t.Fatal(err)
	}
	for _, a := range sim.writes {
		if a == 2<<3|5 {
			t.Fatal("wrote the UserExtra/lock word")
		}
	}
	// Bytes 16-127: block 0 words 4-7, block 1 as a block, block 2 words
	// (7 of 8), block 3 as a block.
	if len(sim.writes) != 4+1+7+1 {
		t.Fatalf("%d writes", len(sim.writes))
	}
}

func TestPublicKeyLayout(t *testing.T) {
	d, sim := initDevice(t)
	var key [64]byte
	for i := range key {
		key[i] = byte(i + 1)
	}
	for i := 0; i < 32; i++ {
		sim.slots[9][4+i] = key[i]
		sim.slots[9][40+i] = key[32+i]
	}
	got, err := d.ReadPublicKey(9)
	if err != nil || got != key {
		t.Fatalf("public key = %x, %v", got, err)
	}
	if _, err = d.ReadPublicKey(3); err != cryptoauth.ErrBadParam {
		t.Fatal("slot 3 cannot hold a public key")
	}
}

func TestSignSequence(t *testing.T) {
	d, sim := initDevice(t)
	sim.cmds = nil
	var digest [32]byte
	digest[0] = 0x42
	sig, err := d.Sign(0, digest)
	if err != nil || sig != sim.sig {
		t.Fatalf("sign = %x, %v", sig, err)
	}
	ops := []cryptoauth.Opcode{cryptoauth.OpRandom, cryptoauth.OpNonce, cryptoauth.OpSign}
	for i, op := range ops {
		if sim.cmds[i].Opcode != op {
			t.Fatalf("command %d = %#x, want %#x", i, sim.cmds[i].Opcode, op)
		}
	}
	if sim.cmds[1].Param1 != NonceModePassthrough|NonceTargetMsgDigBuf || sim.msgDig != digest {
		t.Fatal("digest not loaded into the message digest buffer")
	}
	if sim.cmds[2].Param1 != signModeExternal|signModeSourceMsgDig {
		t.Fatalf("sign mode = %#x", sim.cmds[2].Param1)
	}
}

func TestVerifyExternal(t *testing.T) {
	d, sim := initDevice(t)
	var digest [32]byte
	ok, err := d.VerifyExternal(digest, sim.sig, sim.pubKey)
	if err != nil || !ok {
		t.Fatalf("valid signature: %v %v", ok, err)
	}
	bad := sim.sig
	bad[0] ^= 0xFF
	if ok, err = d.VerifyExternal(digest, bad, sim.pubKey); err != nil || ok {
		t.Fatalf("invalid signature: %v %v", ok, err)
	}
	last := sim.cmds[len(sim.cmds)-1]
	if last.Param2 != verifyKeyP256 || len(last.Data) != 128 {
		t.Fatalf("verify command = %+v", last)
	}
}

func TestSHA256OnDevice(t *testing.T) {
	d, _ := initDevice(t)
	data := bytes.Repeat([]byte("cryptoauth"), 20) // 200 bytes: 3 updates + end.
	got, err := d.SHA256(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(data); got != want {
		t.Fatalf("digest = %x, want %x", got, want)
	}
}

func TestECDHStoredSecret(t *testing.T) {
	d, sim := initDevice(t)
	if _, err := d.ECDH(2, sim.pubKey); err != ErrSecretNotOutput {
		t.Fatalf("stored secret: %v", err)
	}
	sim.clearECD = true
	pms, err := d.ECDH(2, sim.pubKey)
	if err != nil || pms[0] != 0x5A {
		t.Fatalf("clear secret: %x %v", pms, err)
	}
}

func TestReadEncrypted(t *testing.T) {
	d, sim := initDevice(t)
	var key, secret [32]byte
	for i := range key {
		key[i] = byte(0x10 + i)
		secret[i] = byte(0xC0 + i)
	}
	copy(sim.slots[4][:32], key[:])
	copy(sim.slots[1][:32], secret[:])

	var numIn [NumInSize]byte
	got, err := d.ReadEncrypted(1, 0, key, 4, numIn)
	if err != nil {
		t.Fatal(err)
	}
	if got != secret {
		t.Fatalf("decrypted = %x, want %x", got, secret)
	}
}

func TestCounter(t *testing.T) {
	d, _ := initDevice(t)
	v, err := d.CounterRead(1)
	if err != nil || v != 42 {
		t.Fatalf("counter = %d, %v", v, err)
	}
	if _, err = d.CounterRead(2); err != cryptoauth.ErrBadParam {
		t.Fatal("counter 2 accepted")
	}
}
