package cryptoauth

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/crc"
)

func TestCRC16WakeToken(t *testing.T) {
	// The wake token carries a valid CRC over its first two bytes.
	if c := CRC16(wakeTokenOK[:2]); c != [2]byte{wakeTokenOK[2], wakeTokenOK[3]} {
		t.Fatalf("CRC16(04 11) = %x", c)
	}
}

func TestCheckWakeToken(t *testing.T) {
	if err := CheckWakeToken(wakeTokenOK[:]); err != nil {
		t.Fatal(err)
	}
	if err := CheckWakeToken(wakeTokenSelfTestUpstream[:]); err != StatusSelfTestError {
		t.Fatalf("upstream self-test token: %v", err)
	}
	c := CRC16([]byte{0x04, 0x07})
	if err := CheckWakeToken([]byte{0x04, 0x07, c[0], c[1]}); err != StatusSelfTestError {
		t.Fatalf("CRC-valid self-test token: %v", err)
	}
	if err := CheckWakeToken([]byte{0xFF, 0xFF, 0xFF, 0xFF}); err != ErrWakeFailed {
		t.Fatalf("garbage token: %v", err)
	}
}

func TestBuildPacket(t *testing.T) {
	var buf [MaxPacketSize]byte
	p, err := BuildPacket(SoftwareCRC(), buf[:], Command{Opcode: OpRead, Param1: 0x80, Param2: 0x0010})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x07, 0x02, 0x80, 0x10, 0x00}
	if !bytes.Equal(p[:5], want) || len(p) != 7 {
		t.Fatalf("packet = %x", p)
	}
	if c := CRC16(p[:5]); c[0] != p[5] || c[1] != p[6] {
		t.Fatal("bad CRC")
	}

	if _, err = BuildPacket(SoftwareCRC(), buf[:], Command{Data: make([]byte, MaxPacketSize)}); err != ErrBadParam {
		t.Fatal("oversized command accepted")
	}
}

func response(payload ...byte) []byte {
	p := append([]byte{byte(len(payload) + 3)}, payload...)
	c := CRC16(p)
	return append(p, c[0], c[1])
}

func TestCheckResponse(t *testing.T) {
	if _, err := CheckResponse(SoftwareCRC(), response(0x00)); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckResponse(SoftwareCRC(), response(0x0F)); err != StatusExecutionError {
		t.Fatalf("status: %v", err)
	}
	bad := response(1, 2, 3, 4)
	bad[len(bad)-1] ^= 0xFF
	if _, err := CheckResponse(SoftwareCRC(), bad); err != ErrRxCRC {
		t.Fatalf("crc: %v", err)
	}
	if _, err := CheckResponse(SoftwareCRC(), []byte{0x09, 1, 2, 3}); err != ErrRxFail {
		t.Fatalf("length: %v", err)
	}
}

type fakeTransport struct {
	awake      bool
	wakes      int
	idles      int
	sent       [][]byte
	reply      []byte
	busyPolls  int // Receive returns ErrNoResponse this many times.
	failSends  int
	wakeErrors int
}

func (f *fakeTransport) Wake() error {
	f.wakes++
	if f.wakeErrors > 0 {
		f.wakeErrors--
		return ErrWakeFailed
	}
	f.awake = true
	return nil
}
func (f *fakeTransport) Idle() error  { f.idles++; return nil }
func (f *fakeTransport) Sleep() error { f.awake = false; return nil }
func (f *fakeTransport) Send(p []byte) error {
	if f.failSends > 0 {
		f.failSends--
		return ErrNoResponse
	}
	f.sent = append(f.sent, append([]byte{}, p...))
	return nil
}
func (f *fakeTransport) Receive(buf []byte) (int, error) {
	if f.busyPolls > 0 {
		f.busyPolls--
		return 0, ErrNoResponse
	}
	return copy(buf, f.reply), nil
}

func mustDevice(t *testing.T, ft *fakeTransport, typ DeviceType) *Device[*fakeTransport, crc.Software] {
	t.Helper()
	d, err := NewDevice(ft, SoftwareCRC(), typ)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestNewDeviceRejectsWrongCRC(t *testing.T) {
	if _, err := NewDevice(&fakeTransport{}, crc.NewSoftware(crc.CRC32IEEE), ATECC608); err != ErrBadCRC {
		t.Fatalf("CRC-32 accepted: %v", err)
	}
}

func TestExecute(t *testing.T) {
	ft := &fakeTransport{reply: response(0xAA, 0xBB, 0xCC, 0xDD), busyPolls: 3}
	d := mustDevice(t, ft, ATECC608)

	var resp [32]byte
	n, err := d.Execute(Command{Opcode: OpRandom}, resp[:])
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 || !bytes.Equal(resp[:4], []byte{0xAA, 0xBB, 0xCC, 0xDD}) {
		t.Fatalf("payload = %x", resp[:n])
	}
	if ft.wakes != 1 || ft.idles != 1 || len(ft.sent) != 1 {
		t.Fatalf("wakes=%d idles=%d sends=%d", ft.wakes, ft.idles, len(ft.sent))
	}

	// The device was idled, so the next command wakes it again.
	if _, err = d.Execute(Command{Opcode: OpRandom}, resp[:]); err != nil {
		t.Fatal(err)
	}
	if ft.wakes != 2 {
		t.Fatalf("wakes = %d, want 2", ft.wakes)
	}
}

func TestExecuteRetriesAndErrors(t *testing.T) {
	ft := &fakeTransport{reply: response(0x00), failSends: 1, wakeErrors: 1}
	d := mustDevice(t, ft, ATECC608)
	if _, err := d.Execute(Command{Opcode: OpWrite}, nil); err != nil {
		t.Fatalf("retry: %v", err)
	}

	ft = &fakeTransport{reply: response(byte(StatusCheckMacVerify))}
	d = mustDevice(t, ft, ATECC608)
	if _, err := d.Execute(Command{Opcode: OpVerify}, nil); !IsVerifyFailure(err) {
		t.Fatalf("verify failure: %v", err)
	}

	// Opcodes the device does not implement are rejected without bus traffic.
	ft = &fakeTransport{}
	d = mustDevice(t, ft, ATSHA204A)
	if _, err := d.Execute(Command{Opcode: OpSign}, nil); err != ErrUnsupported || len(ft.sent) != 0 {
		t.Fatalf("unsupported: %v", err)
	}

	// A small response buffer is reported.
	ft = &fakeTransport{reply: response(1, 2, 3, 4, 5)}
	d = mustDevice(t, ft, ATECC608)
	var small [2]byte
	if _, err := d.Execute(Command{Opcode: OpRead}, small[:]); err != ErrSmallBuffer {
		t.Fatalf("small buffer: %v", err)
	}
}

func TestExecuteTimeout(t *testing.T) {
	ft := &fakeTransport{reply: response(0), busyPolls: 1 << 30}
	d := mustDevice(t, ft, ATECC608)
	start := time.Now()
	if _, err := d.Execute(Command{Opcode: OpRead}, nil); err != ErrTimeout {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("timeout took too long")
	}
}

func TestExecutionTimeTables(t *testing.T) {
	d, ok := ExecutionTime(ATECC608, ClockDividerM0, OpSign)
	if !ok || d != 115*time.Millisecond {
		t.Fatalf("608 M0 sign = %v %v", d, ok)
	}
	if d, _ = ExecutionTime(ATECC608, ClockDividerM2|0x05, OpVerify); d != 1085*time.Millisecond {
		t.Fatalf("608 M2 verify = %v", d)
	}
	if _, ok = ExecutionTime(ATECC508A, 0, OpAES); ok {
		t.Fatal("508A must not support AES")
	}
}

func TestAddressAndZoneSize(t *testing.T) {
	if a, _ := Address(ZoneData, 8, 3, 2); a != 8<<3|2|3<<8 {
		t.Fatalf("data address = %#x", a)
	}
	if a, _ := Address(ZoneConfig, 0, 2, 5); a != 2<<3|5 {
		t.Fatalf("config address = %#x", a)
	}
	if _, err := Address(ZoneData, 16, 0, 0); err != ErrBadParam {
		t.Fatal("slot 16 accepted")
	}
	if s, _ := ZoneSize(ATECC608, ZoneData, 8); s != 416 {
		t.Fatalf("slot 8 size = %d", s)
	}
}

func TestSleepWakesIdleDevice(t *testing.T) {
	ft := &fakeTransport{reply: response(0x00)}
	d := mustDevice(t, ft, ATECC608)
	if _, err := d.Execute(Command{Opcode: OpRandom}, nil); err != nil {
		t.Fatal(err)
	}
	wakes := ft.wakes
	if err := d.Sleep(); err != nil {
		t.Fatal(err)
	}
	if ft.wakes != wakes+1 || ft.awake {
		t.Fatalf("Sleep from idle must wake first (wakes %d -> %d, awake=%v)", wakes, ft.wakes, ft.awake)
	}
	// Sleeping again is a no-op.
	if err := d.Sleep(); err != nil || ft.wakes != wakes+1 {
		t.Fatal("second Sleep should not touch the bus")
	}
}
