package ieee802154

import (
	"bytes"
	"testing"
	"time"
)

// wireLink delivers frames to its peer through the real codec.
type wireLink struct {
	pan   uint16
	short uint16
	ext   [8]byte
	seq   uint8
	peer  *wireLink
	rx    chan []byte
	sent  []Frame
}

func newWirePair() (*wireLink, *wireLink) {
	a := &wireLink{pan: 0x1234, short: 0x0001, ext: [8]byte{1, 1, 1, 1, 1, 1, 1, 1}, rx: make(chan []byte, 8)}
	b := &wireLink{pan: 0x1234, short: 0x0002, ext: [8]byte{2, 2, 2, 2, 2, 2, 2, 2}, rx: make(chan []byte, 8)}
	a.peer, b.peer = b, a
	return a, b
}

func (l *wireLink) PANID() uint16         { return l.pan }
func (l *wireLink) ShortAddr() uint16     { return l.short }
func (l *wireLink) ExtendedAddr() [8]byte { return l.ext }
func (l *wireLink) NextSeq() uint8        { l.seq++; return l.seq }
func (l *wireLink) TransmitFrame(f *Frame) error {
	var buf [MaxMACFrameLen]byte
	n, err := EncodeFrame(f, buf[:])
	if err != nil {
		return err
	}
	l.sent = append(l.sent, *f)
	l.peer.rx <- append([]byte(nil), buf[:n]...)
	return nil
}
func (l *wireLink) ReceiveFrame(timeout time.Duration) (Frame, error) {
	select {
	case raw := <-l.rx:
		var f Frame
		_, err := DecodeFrame(raw, &f)
		f.RSSI, f.LQI = -40, 200
		return f, err
	case <-time.After(timeout):
		return Frame{}, ErrTimeout
	}
}

func TestDataOverLink(t *testing.T) {
	a, b := newWirePair()
	da, db := NewDataOverLink(a), NewDataOverLink(b)

	if err := da.SendData(Address{Mode: AddrShort, PANID: 0x1234, Short: 0x0002}, []byte("hi"), 0); err != nil {
		t.Fatal(err)
	}
	if !a.sent[0].AckRequest {
		t.Fatal("unicast must request an ACK")
	}
	var buf [16]byte
	ind, n, err := db.ReceiveData(buf[:], time.Second)
	if err != nil || string(buf[:n]) != "hi" {
		t.Fatalf("receive: %q %v", buf[:n], err)
	}
	if ind.Broadcast || ind.Src.Mode != AddrShort || ind.Src.Short != 1 || ind.Src.PANID != 0x1234 || !ind.HasRSSI || ind.RSSI != -40 {
		t.Fatalf("indication: %+v", ind)
	}

	// Extended destination, no ACK.
	if err := da.SendData(Address{Mode: AddrExtended, PANID: 0x1234, Ext: b.ext}, []byte{9}, DataNoAck); err != nil {
		t.Fatal(err)
	}
	if a.sent[1].AckRequest {
		t.Fatal("DataNoAck ignored")
	}
	if _, n, err := db.ReceiveData(buf[:], time.Second); err != nil || n != 1 {
		t.Fatalf("extended: %v", err)
	}

	// Broadcast to all PANs is never acknowledged.
	if err := da.SendData(BroadcastAddress(0x1234), []byte{1, 2, 3}, DataAllPANs); err != nil {
		t.Fatal(err)
	}
	if a.sent[2].AckRequest || a.sent[2].DstPANID != 0xFFFF {
		t.Fatalf("broadcast frame: %+v", a.sent[2])
	}
	if ind, _, err := db.ReceiveData(buf[:], time.Second); err != nil || !ind.Broadcast {
		t.Fatalf("broadcast: %+v %v", ind, err)
	}

	// A frame for someone else is skipped; a short buffer is reported.
	_ = da.SendData(Address{Mode: AddrShort, PANID: 0x1234, Short: 0x0099}, []byte{0}, 0)
	_ = da.SendData(Address{Mode: AddrShort, PANID: 0x1234, Short: 0x0002}, bytes.Repeat([]byte{7}, 20), 0)
	if _, _, err := db.ReceiveData(buf[:], time.Second); err != ErrShortBuffer {
		t.Fatalf("short buffer: %v", err)
	}
	if _, _, err := db.ReceiveData(buf[:], 10*time.Millisecond); err != ErrTimeout {
		t.Fatalf("timeout: %v", err)
	}
}
