package xbee

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/drivers/digi/xbee/xbeetest"
)

func soon() time.Time { return time.Now().Add(200 * time.Millisecond) }

func TestCodecRoundTrip(t *testing.T) {
	data := []byte{0x11, 0x7E, 0x7D, 0x13, 0x00, 0xFF, 0x11}
	for _, esc := range []bool{false, true} {
		var wire [64]byte
		n, err := encodeFrame(wire[:], data, esc)
		if err != nil {
			t.Fatal(err)
		}
		if want := xbeetest.Encode(data, esc); !bytes.Equal(wire[:n], want) {
			t.Fatalf("escaped=%v: %x, want %x", esc, wire[:n], want)
		}
		d := decoder{escaped: esc}
		var got []byte
		// Noise, a frame with a bad checksum, then the frame.
		bad := append([]byte(nil), wire[:n]...)
		bad[len(bad)-1] ^= 1
		stream := append(append([]byte{0x00, 0x55}, bad...), wire[:n]...)
		for _, b := range stream {
			if d.feed(b) {
				got = append([]byte(nil), d.frame()...)
			}
		}
		if !bytes.Equal(got, data) || d.BadFrames != 1 {
			t.Fatalf("escaped=%v: decoded %x, bad %d", esc, got, d.BadFrames)
		}
	}
	if _, err := encodeFrame(make([]byte, 4), data, false); err != ErrShortBuffer {
		t.Fatalf("short dst: %v", err)
	}
	if _, err := encodeFrame(make([]byte, maxWireLen), make([]byte, MaxFrameData+1), false); err != ErrFrameTooLarge {
		t.Fatalf("oversize: %v", err)
	}
}

// statusFor answers every request with a successful 0x8B for its frame ID.
func statusFor(m *xbeetest.Module, f []byte) {
	if len(f) > 1 && f[1] != 0 {
		m.Emit([]byte{FrameTransmitStatus, f[1], 0x12, 0x34, 0, DeliveryStatusSuccess, 0})
	}
}

func TestUARTFragmentedEscapedRequest(t *testing.T) {
	m := xbeetest.New(true)
	m.ReadChunk = 3
	m.Script = func(m *xbeetest.Module, f []byte) {
		// A stale status for another ID first: it must be ignored.
		m.Emit([]byte{FrameTransmitStatus, f[1] + 1, 0, 0, 0, 0x21, 0})
		statusFor(m, f)
	}
	api := NewAPI(NewUART(m, true))
	req := []byte{FrameExplicitRequest, 0, 0x7E, 0x11, 0x13, 0x7D}
	st, err := api.Request(req, soon())
	if err != nil {
		t.Fatal(err)
	}
	if st.Delivery != DeliveryStatusSuccess || st.Dst16 != 0x1234 || st.FrameID != m.Received[0][1] {
		t.Fatalf("status %+v", st)
	}
	if !bytes.Equal(m.Received[0][2:], req[2:]) {
		t.Fatalf("module got %x", m.Received[0])
	}
}

func TestRequestTimeoutRetiresID(t *testing.T) {
	m := xbeetest.New(false)
	api := NewAPI(NewUART(m, false))
	if _, err := api.Request([]byte{FrameExplicitRequest, 0}, time.Now().Add(5*time.Millisecond)); err != ErrTimeout {
		t.Fatalf("timeout: %v", err)
	}
	lost := m.Received[0][1]
	m.Script = func(m *xbeetest.Module, f []byte) {
		// The late status of the lost request arrives first.
		m.Emit([]byte{FrameTransmitStatus, lost, 0, 0, 0, 0, 0})
		m.Emit([]byte{FrameTransmitStatus, f[1], 0, 1, 0, 0, 0})
	}
	for i := 0; i < 300; i++ {
		st, err := api.Request([]byte{FrameExplicitRequest, 0}, soon())
		if err != nil {
			t.Fatalf("request %d (lost ID %d, last sent %x): %v", i, lost, m.Received[len(m.Received)-1], err)
		}
		if st.FrameID == lost || st.Dst16 != 1 {
			t.Fatalf("request %d matched %+v (lost ID %d)", i, st, lost)
		}
	}
}

func TestModemResetFailsRequest(t *testing.T) {
	m := xbeetest.New(false)
	m.Script = func(m *xbeetest.Module, f []byte) { m.Emit([]byte{FrameModemStatus, ModemStatusHWReset}) }
	api := NewAPI(NewUART(m, false))
	if _, err := api.Request([]byte{FrameExplicitRequest, 0}, soon()); err != ErrModemReset {
		t.Fatalf("reset: %v", err)
	}
	if api.Resets != 1 {
		t.Fatalf("resets %d", api.Resets)
	}
}

func TestIndicationQueueOverflow(t *testing.T) {
	m := xbeetest.New(false)
	m.Script = func(m *xbeetest.Module, f []byte) {
		for i := 0; i < indicationQueueLen+2; i++ {
			m.Emit([]byte{FrameExplicitRxInd, byte(i)})
		}
		statusFor(m, f)
	}
	api := NewAPI(NewUART(m, false))
	if _, err := api.Request([]byte{FrameExplicitRequest, 0}, soon()); err != nil {
		t.Fatal(err)
	}
	var buf [8]byte
	if _, err := api.Receive(buf[:], soon()); err != ErrOverflow {
		t.Fatalf("overflow: %v", err)
	}
	for i := 0; i < indicationQueueLen; i++ {
		n, err := api.Receive(buf[:], soon())
		if err != nil || n != 2 || buf[1] != byte(i) {
			t.Fatalf("indication %d: %x %v", i, buf[:n], err)
		}
	}
	if _, err := api.Receive(buf[:], time.Now().Add(5*time.Millisecond)); err != ErrTimeout {
		t.Fatalf("empty: %v", err)
	}
}

func TestSPIFrameSpansWrite(t *testing.T) {
	m := xbeetest.New(false)
	tr, err := NewSPI(xbeetest.SPIBus{M: m}, m.CS, m.ATTN)
	if err != nil {
		t.Fatal(err)
	}
	if m.CS.GetMode() == 0 || !m.CS.IsHigh() {
		t.Fatal("nSSEL not configured as a high output")
	}
	api := NewAPI(tr)
	req := []byte{FrameExplicitRequest, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	ind := []byte{FrameExplicitRxInd, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	// The indication starts on MISO halfway through the request and ends
	// after it; the status follows once the request is complete.
	m.EmitRaw(make([]byte, 11)...)
	m.Emit(ind)
	m.Script = statusFor
	st, err := api.Request(req, soon())
	if err != nil || st.Dst16 != 0x1234 {
		t.Fatalf("request: %+v %v", st, err)
	}
	var buf [32]byte
	n, err := api.Receive(buf[:], soon())
	if err != nil || !bytes.Equal(buf[:n], ind) {
		t.Fatalf("indication: %x %v", buf[:n], err)
	}
	if m.CSLowDuringTransfer != m.Transfers || !m.CS.IsHigh() {
		t.Fatalf("nSSEL: %d of %d transfers selected, high=%v", m.CSLowDuringTransfer, m.Transfers, m.CS.IsHigh())
	}

	// Idle nATTN: no transfers, timeout.
	before := m.Transfers
	if _, err := api.Receive(buf[:], time.Now().Add(5*time.Millisecond)); err != ErrTimeout {
		t.Fatalf("idle: %v", err)
	}
	if m.Transfers != before {
		t.Fatal("clocked the bus while nATTN was idle")
	}

	// A transfer error is returned and nSSEL is released.
	m.TransferErr = xbeetest.ErrTransfer
	if _, err := api.Request(req, soon()); err != xbeetest.ErrTransfer {
		t.Fatalf("transfer error: %v", err)
	}
	if !m.CS.IsHigh() {
		t.Fatal("nSSEL left low after an error")
	}
}

func TestSPIQueueOverflow(t *testing.T) {
	m := xbeetest.New(false)
	tr, _ := NewSPI(xbeetest.SPIBus{M: m}, m.CS, m.ATTN)
	for i := 0; i < spiQueueLen+1; i++ {
		m.Emit([]byte{FrameExplicitRxInd, byte(i)})
	}
	if err := tr.WriteFrame([]byte{FrameExplicitRequest, 0}, soon()); err != nil {
		t.Fatal(err)
	}
	var buf [8]byte
	if _, err := tr.ReadFrame(buf[:], soon()); err != ErrOverflow {
		t.Fatalf("overflow: %v", err)
	}
	for i := 0; i < spiQueueLen; i++ {
		if n, err := tr.ReadFrame(buf[:], soon()); err != nil || buf[1] != byte(i) {
			t.Fatalf("frame %d: %x %v", i, buf[:n], err)
		}
	}
}
