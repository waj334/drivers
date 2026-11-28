package bluetooth

import (
	"encoding/binary"
	"testing"
	"time"
)

// fakeController answers HCI commands written to it with Command Complete
// events. Reads are non-blocking, like the STM32 UART HAL.
type fakeController struct {
	out      []byte   // bytes waiting to be read by the host
	opcodes  []uint16 // commands received, in order
	in       []byte
	addr     [6]byte // little-endian, as on the wire
	extra    []byte  // injected before the next response
	failNext uint8
}

func (f *fakeController) Read(p []byte) (int, error) {
	n := copy(p, f.out)
	f.out = f.out[n:]
	return n, nil
}

func (f *fakeController) Write(p []byte) (int, error) {
	f.in = append(f.in, p...)
	for len(f.in) >= 4 && f.in[0] == byte(PacketCommand) {
		n := int(f.in[3])
		if len(f.in) < 4+n {
			break
		}
		op := binary.LittleEndian.Uint16(f.in[1:])
		params := f.in[4 : 4+n]
		f.in = f.in[4+n:]
		f.opcodes = append(f.opcodes, op)
		f.respond(op, params)
	}
	return len(p), nil
}

func (f *fakeController) respond(op uint16, params []byte) {
	ret := []byte{f.failNext}
	f.failNext = 0
	switch op {
	case OpReadBDAddr:
		ret = append(ret, f.addr[:]...)
	case OpVendorWriteBDAddr:
		copy(f.addr[:], params)
	case OpReadLocalVersion:
		ret = append(ret, 9, 0x34, 0x12, 9, 0x0F, 0x00, 0x78, 0x56)
	}
	f.out = append(f.out, f.extra...)
	f.extra = nil
	evt := []byte{byte(PacketEvent), eventCommandComplete, byte(3 + len(ret)), 1, byte(op), byte(op >> 8)}
	f.out = append(f.out, append(evt, ret...)...)
}

func TestInitializeWithPatch(t *testing.T) {
	f := &fakeController{}
	patch := []byte{
		0x4C, 0xFC, 0x06, 0x00, 0x00, 0x20, 0x00, 0xAA, 0xBB, // Write_RAM
		0x4E, 0xFC, 0x04, 0xFF, 0xFF, 0xFF, 0xFF, // Launch_RAM
	}
	var bauds []uint32
	d := New(Config{
		Transport:       f,
		Patch:           patch,
		SetHostBaudRate: func(b uint32) error { bauds = append(bauds, b); return nil },
		Address:         [6]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66},
	})
	if err := d.Initialize(); err != nil {
		t.Fatal(err)
	}

	want := []uint16{OpReset, OpVendorDownloadMini, OpVendorWriteRAM, OpVendorLaunchRAM, OpReset, OpVendorWriteBDAddr}
	if len(f.opcodes) != len(want) {
		t.Fatalf("opcodes %x, want %x", f.opcodes, want)
	}
	for i := range want {
		if f.opcodes[i] != want[i] {
			t.Fatalf("opcodes %x, want %x", f.opcodes, want)
		}
	}
	if len(bauds) != 2 || bauds[0] != DefaultBaudRate || bauds[1] != DefaultBaudRate {
		t.Fatalf("host baud changes %v", bauds)
	}

	addr, err := d.Address()
	if err != nil {
		t.Fatal(err)
	}
	if addr != [6]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66} {
		t.Fatalf("address %x", addr)
	}
}

func TestCommandErrorAndQueue(t *testing.T) {
	f := &fakeController{}
	d := New(Config{Transport: f, CommandTimeout: 100 * time.Millisecond})

	// An unrelated LE meta event and some line noise arrive before the reply.
	f.extra = []byte{0x00, 0xFF, byte(PacketEvent), 0x3E, 0x02, 0x01, 0x02}
	f.failNext = 0x0C
	_, err := d.Command(OpReset, nil, nil)
	e, ok := err.(*Error)
	if !ok || e.Status != 0x0C || e.Opcode != OpReset {
		t.Fatalf("err = %v", err)
	}
	if e.Error() != "bluetooth: command 0x0c03 failed: status 0x0c" {
		t.Fatalf("message %q", e.Error())
	}

	var buf [64]byte
	typ, n, err := d.ReadPacket(buf[:], 0)
	if err != nil || typ != PacketEvent || n != 4 || buf[0] != 0x3E {
		t.Fatalf("queued packet: typ=%d n=%d err=%v %x", typ, n, err, buf[:n])
	}

	if _, _, err = d.ReadPacket(buf[:], 5*time.Millisecond); err != ErrTimeout {
		t.Fatalf("expected timeout, got %v", err)
	}

	v, err := d.LocalVersion()
	if err != nil || v.HCIRevision != 0x1234 || v.Manufacturer != 0x000F || v.LMPSubversion != 0x5678 {
		t.Fatalf("version %+v err %v", v, err)
	}
}

func TestBadPatch(t *testing.T) {
	f := &fakeController{}
	d := New(Config{Transport: f, Patch: []byte{0x4C, 0xFC, 0x10, 0x00}})
	if err := d.Initialize(); err != ErrBadPatch {
		t.Fatalf("err = %v", err)
	}
}

func TestBaudRateNeedsHostControl(t *testing.T) {
	d := New(Config{Transport: &fakeController{}, BaudRate: 3000000})
	if err := d.Initialize(); err != ErrNoBaudControl {
		t.Fatalf("err = %v", err)
	}
}
