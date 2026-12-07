package i2c

import (
	"bytes"
	"testing"

	"pkg.si-go.dev/drivers/microchip/cryptoauth"
)

type nack struct{}

func (nack) Error() string { return "nack" }

type op struct {
	write bool
	addr  uint16
	data  []byte
	clock uint32
}

// fakeBus simulates an I2C controller with one CryptoAuth device.
type fakeBus struct {
	clock      uint32
	log        []op
	awake      bool
	busyReads  int    // Address NACKs before the response is ready.
	response   []byte // Output buffer of the device.
	readPos    int
	failClock  bool
	selfTestKO bool
}

func (b *fakeBus) SetFrequency(hz uint32) error {
	if b.failClock {
		return nack{}
	}
	b.clock = hz
	return nil
}

func (b *fakeBus) Frequency() uint32 { return b.clock }

func (b *fakeBus) Tx(addr uint16, w, r []byte) error {
	if len(w) > 0 || len(r) == 0 {
		if _, err := b.write(addr, w); err != nil {
			return err
		}
	}
	if len(r) > 0 {
		_, err := b.read(addr, r)
		return err
	}
	return nil
}

func (b *fakeBus) write(addr uint16, data []byte) (int, error) {
	b.log = append(b.log, op{write: true, addr: addr, data: append([]byte{}, data...), clock: b.clock})
	if addr == 0x00 {
		if b.clock <= MaxWakeClockHz {
			b.awake = true
			b.readPos = 0
			if b.selfTestKO {
				c := cryptoauth.CRC16([]byte{0x04, 0x07})
				b.response = []byte{0x04, 0x07, c[0], c[1]}
			} else {
				b.response = []byte{0x04, 0x11, 0x33, 0x43}
			}
		}
		return 0, nack{}
	}
	if !b.awake {
		return 0, nack{}
	}
	if len(data) > 0 && data[0] == 0x00 && b.busyReads > 0 {
		b.busyReads--
		return 0, nack{}
	}
	if len(data) > 0 && data[0] == 0x00 {
		b.readPos = 0
	}
	return len(data), nil
}

func (b *fakeBus) read(addr uint16, data []byte) (int, error) {
	b.log = append(b.log, op{addr: addr, clock: b.clock})
	if !b.awake {
		return 0, nack{}
	}
	n := copy(data, b.response[b.readPos:])
	b.readPos += n
	return n, nil
}

func TestWakeLowersClock(t *testing.T) {
	bus := &fakeBus{clock: 400_000}
	tr := New(bus, Config{})
	if err := tr.Wake(); err != nil {
		t.Fatal(err)
	}
	if bus.clock != 400_000 {
		t.Fatalf("clock not restored: %d", bus.clock)
	}
	if w := bus.log[0]; !w.write || w.addr != 0x00 || w.clock != MaxWakeClockHz || len(w.data) != 0 {
		t.Fatalf("wake pulse = %+v", w)
	}
	if r := bus.log[1]; r.write || r.addr != DefaultAddress {
		t.Fatalf("token read = %+v", r)
	}
}

func TestWakeErrors(t *testing.T) {
	bus := &fakeBus{clock: 400_000, failClock: true}
	if err := New(bus, Config{}).Wake(); err != cryptoauth.ErrNoClockChange {
		t.Fatalf("err = %v", err)
	}

	bus = &fakeBus{clock: 100_000, selfTestKO: true}
	if err := New(bus, Config{}).Wake(); err != cryptoauth.StatusSelfTestError {
		t.Fatalf("err = %v", err)
	}
}

func TestSendReceive(t *testing.T) {
	bus := &fakeBus{clock: 100_000}
	tr := New(bus, Config{Address: 0x61})
	if err := tr.Wake(); err != nil {
		t.Fatal(err)
	}

	pkt := []byte{0x07, 0x02, 0x00, 0x00, 0x00, 0xAA, 0xBB}
	if err := tr.Send(pkt); err != nil {
		t.Fatal(err)
	}
	last := bus.log[len(bus.log)-1]
	if last.addr != 0x61 || !bytes.Equal(last.data, append([]byte{0x03}, pkt...)) {
		t.Fatalf("command write = %+v", last)
	}

	// Busy: the device NACKs the word address reset.
	resp := []byte{0x07, 1, 2, 3, 4, 0, 0}
	c := cryptoauth.CRC16(resp[:5])
	resp[5], resp[6] = c[0], c[1]
	bus.response = resp
	bus.busyReads = 1

	var buf [cryptoauth.MaxPacketSize]byte
	if _, err := tr.Receive(buf[:]); err != cryptoauth.ErrNoResponse {
		t.Fatalf("busy: err = %v", err)
	}
	n, err := tr.Receive(buf[:])
	if err != nil || n != 7 || !bytes.Equal(buf[:n], resp) {
		t.Fatalf("receive = %x, %v", buf[:n], err)
	}

	if err = tr.Idle(); err != nil {
		t.Fatal(err)
	}
	if l := bus.log[len(bus.log)-1]; !bytes.Equal(l.data, []byte{0x02}) {
		t.Fatalf("idle = %x", l.data)
	}
	if err = tr.Sleep(); err != nil {
		t.Fatal(err)
	}
	if l := bus.log[len(bus.log)-1]; !bytes.Equal(l.data, []byte{0x01}) {
		t.Fatalf("sleep = %x", l.data)
	}
}

func TestReceiveRejectsBadLength(t *testing.T) {
	bus := &fakeBus{clock: 100_000}
	tr := New(bus, Config{})
	_ = tr.Wake()
	bus.response = []byte{0x02, 0x00}
	var buf [16]byte
	if _, err := tr.Receive(buf[:]); err != cryptoauth.ErrRxFail {
		t.Fatalf("short count: %v", err)
	}
	bus.response = []byte{0x40}
	bus.readPos = 0
	if _, err := tr.Receive(buf[:]); err != cryptoauth.ErrSmallBuffer {
		t.Fatalf("long count: %v", err)
	}
}
