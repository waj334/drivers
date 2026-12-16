package cdc

import (
	"bytes"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/uart"
	"pkg.si-go.dev/chip/core/hal/usb"
)

var _ uart.UART = (*Port[*mockUSBController])(nil)

// singlePortFSConfig is the configuration descriptor the single-port
// device sent before Ports existed; Device must still send it byte for byte.
var singlePortFSConfig = []byte{
	9, 0x02, 75, 0x00, 2, 1, 0, 0x80, 250,
	8, 0x0B, 0, 2, 0x02, 0x02, 0x01, 0,
	9, 0x04, 0, 0, 1, 0x02, 0x02, 0x01, 0,
	5, 0x24, 0x00, 0x10, 0x01,
	5, 0x24, 0x01, 0x00, 0x01,
	4, 0x24, 0x02, 0x06,
	5, 0x24, 0x06, 0x00, 0x01,
	7, 0x05, 0x81, 0x03, 16, 0x00, 16,
	9, 0x04, 1, 0, 2, 0x0A, 0x00, 0x00, 0,
	7, 0x05, 0x02, 0x02, 64, 0x00, 0,
	7, 0x05, 0x82, 0x02, 64, 0x00, 0,
}

func getDescriptor(m *mockUSBController, descType, index uint8) []byte {
	m.sentLen = 0
	m.cb.OnSetup(m.cb.Context, usb.SetupPacket{
		RequestType: 0x80, Request: 0x06,
		Value: uint16(descType)<<8 | uint16(index), Length: 0xFFFF,
	})
	return append([]byte(nil), m.sentBuf[:m.sentLen]...)
}

func configure(m *mockUSBController) {
	m.cb.OnBusReset(m.cb.Context)
	m.cb.OnSetup(m.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x09, Value: 1})
	m.cb.OnTransferComplete(m.cb.Context, 0, true, nil)
}

// setLineState sends SET_CONTROL_LINE_STATE to interface iface.
func setLineState(m *mockUSBController, iface uint16, state uint16) {
	m.cb.OnSetup(m.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetControlLineState, Value: state, Index: iface})
	m.cb.OnTransferComplete(m.cb.Context, 0, true, nil)
}

// setBaud sends SET_LINE_CODING (8N1) to interface iface.
func setBaud(m *mockUSBController, iface uint16, baud uint32) {
	m.cb.OnSetup(m.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetLineCoding, Length: 7, Index: iface})
	m.cb.OnTransferComplete(m.cb.Context, 0, false, []byte{byte(baud), byte(baud >> 8), byte(baud >> 16), byte(baud >> 24), 0, 0, 8})
	m.cb.OnTransferComplete(m.cb.Context, 0, true, nil)
}

func TestDeviceConfigDescriptorUnchanged(t *testing.T) {
	mock := &mockUSBController{}
	New(mock, Config{})
	got := getDescriptor(mock, descConfiguration, 0)
	if !bytes.Equal(got, singlePortFSConfig) {
		t.Fatalf("config descriptor\n got % x\nwant % x", got, singlePortFSConfig)
	}
	stalls := mock.stallCount
	getDescriptor(mock, descDeviceQualifier, 0)
	if mock.stallCount != stalls+1 {
		t.Fatal("a full-speed device must stall GET_DESCRIPTOR(device qualifier)")
	}
}

func newTwoPorts(t *testing.T, mock *mockUSBController, cfgs [2]PortConfig) (*Ports[*mockUSBController], *[2]Port[*mockUSBController]) {
	t.Helper()
	var dev Ports[*mockUSBController]
	var ports [2]Port[*mockUSBController]
	if err := dev.Init(mock, DeviceConfig{VendorID: 0x16C0, ProductID: 0x048B}, ports[:], cfgs[:]); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return &dev, &ports
}

func TestPortsDescriptors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		speed    usb.Speed
		bulk     uint16
		interval byte
	}{
		{"full speed", usb.FullSpeed, 64, 16},
		{"high speed", usb.HighSpeed, 512, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockUSBController{speed: tc.speed}
			newTwoPorts(t, mock, [2]PortConfig{{Name: "stdio"}, {Name: "debug"}})

			cfg := getDescriptor(mock, descConfiguration, 0)
			if len(cfg) != 9+2*66 || int(cfg[2])|int(cfg[3])<<8 != len(cfg) {
				t.Fatalf("config descriptor length %d (wTotalLength %d), want %d", len(cfg), int(cfg[2])|int(cfg[3])<<8, 9+2*66)
			}
			if cfg[4] != 4 {
				t.Fatalf("bNumInterfaces = %d, want 4", cfg[4])
			}
			for i := 0; i < 2; i++ {
				f := cfg[9+i*66:]
				if f[1] != 0x0B || f[2] != byte(2*i) || f[7] != byte(4+i) {
					t.Fatalf("port %d IAD = % x", i, f[:8])
				}
				if f[34] != byte(2*i) || f[35] != byte(2*i+1) {
					t.Fatalf("port %d union = % x", i, f[30:36])
				}
				notify := f[36:43]
				if notify[2] != 0x80|byte(1+2*i) || notify[6] != tc.interval {
					t.Fatalf("port %d notification endpoint = % x", i, notify)
				}
				out, in := f[52:59], f[59:66]
				if out[2] != byte(2+2*i) || in[2] != 0x80|byte(2+2*i) {
					t.Fatalf("port %d bulk endpoints = % x / % x", i, out, in)
				}
				if mps := uint16(in[4]) | uint16(in[5])<<8; mps != tc.bulk {
					t.Fatalf("port %d bulk max packet %d, want %d", i, mps, tc.bulk)
				}
			}

			name := getDescriptor(mock, descString, 5)
			if string([]byte{name[2], name[4], name[6], name[8], name[10]}) != "debug" {
				t.Fatalf("port 1 name descriptor = % x", name)
			}

			stalls := mock.stallCount
			qual := getDescriptor(mock, descDeviceQualifier, 0)
			other := getDescriptor(mock, descOtherSpeed, 0)
			if tc.speed == usb.FullSpeed {
				if mock.stallCount != stalls+2 {
					t.Fatal("full speed must stall the device qualifier and other-speed configuration")
				}
				return
			}
			if len(qual) != 10 || qual[1] != descDeviceQualifier {
				t.Fatalf("device qualifier = % x", qual)
			}
			if other[1] != descOtherSpeed || other[9+59+4] != 64 {
				t.Fatalf("other-speed configuration should describe 64-byte full-speed bulk: % x", other)
			}

			configure(mock)
			if mock.epSizes[2] != tc.bulk || mock.epSizes[4] != tc.bulk || mock.epSizes[3] != 16 {
				t.Fatalf("configured endpoint sizes %v", mock.epSizes[:5])
			}
		})
	}
}

func TestPortsRouting(t *testing.T) {
	var rx0, tx0, rx1, tx1 [128]byte
	mock := &mockUSBController{speed: usb.HighSpeed}
	touched := -1
	dev, ports := newTwoPorts(t, mock, [2]PortConfig{
		{Name: "stdio", RXBuffer: rx0[:], TXBuffer: tx0[:], TouchBaud: 134, OnTouch: func() { touched = 0 }},
		{Name: "debug", RXBuffer: rx1[:], TXBuffer: tx1[:], TouchBaud: 134, OnTouch: func() { touched = 1 }},
	})
	configure(mock)

	// DTR on port 1 only.
	setLineState(mock, 2, 0x01)
	if ports[0].Connected() || !ports[1].Connected() {
		t.Fatalf("Connected = %v, %v; want false, true", ports[0].Connected(), ports[1].Connected())
	}

	// Line coding lands on the addressed port.
	setBaud(mock, 2, 9600)
	if ports[0].BaudRate() != 115200 || ports[1].BaudRate() != 9600 {
		t.Fatalf("BaudRate = %d, %d; want 115200, 9600", ports[0].BaudRate(), ports[1].BaudRate())
	}

	// Bulk OUT on EP4 goes to port 1.
	mock.cb.OnTransferComplete(mock.cb.Context, 4, false, []byte("dbg"))
	if ports[0].Buffered() != 0 || ports[1].Buffered() != 3 {
		t.Fatalf("Buffered = %d, %d; want 0, 3", ports[0].Buffered(), ports[1].Buffered())
	}

	// Port 1 writes on EP4; port 0 (no DTR) drops its output.
	if _, err := ports[1].WriteString("hello"); err != nil {
		t.Fatal(err)
	}
	if mock.lastSendEP != 4 || string(mock.sentBuf[:mock.sentLen]) != "hello" {
		t.Fatalf("sent %q on EP%d, want \"hello\" on EP4", mock.sentBuf[:mock.sentLen], mock.lastSendEP)
	}
	mock.cb.OnTransferComplete(mock.cb.Context, 4, true, nil)
	mock.sentLen = 0
	ports[0].WriteString("dropped")
	if mock.sentLen != 0 {
		t.Fatal("a port without DTR must not send")
	}

	// A 1200-baud touch is ignored when the port's touch rate is 134.
	setBaud(mock, 2, 1200)
	setLineState(mock, 2, 0x00)
	if touched != -1 {
		t.Fatal("touch fired at the wrong baud rate")
	}

	// 134 baud then DTR low on port 1 fires port 1's touch after the
	// status stage.
	setLineState(mock, 2, 0x01)
	setBaud(mock, 2, 134)
	setLineState(mock, 2, 0x00)
	if touched != 1 || !mock.stopped {
		t.Fatalf("touched = %d, stopped = %v; want port 1 and a stopped controller", touched, mock.stopped)
	}
	_ = dev

	// Class requests to a missing interface stall.
	stalls := mock.stallCount
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetControlLineState, Index: 4})
	if mock.stallCount != stalls+1 {
		t.Fatal("class request to interface 4 should stall")
	}
}

func TestPortsInitRejectsBadCounts(t *testing.T) {
	mock := &mockUSBController{}
	var dev Ports[*mockUSBController]
	var ports [MaxPorts + 1]Port[*mockUSBController]
	var cfgs [MaxPorts + 1]PortConfig
	if dev.Init(mock, DeviceConfig{}, ports[:], cfgs[:0]) == nil {
		t.Fatal("zero ports accepted")
	}
	if dev.Init(mock, DeviceConfig{}, ports[:], cfgs[:]) == nil {
		t.Fatal("more than MaxPorts accepted")
	}
	if dev.Init(mock, DeviceConfig{}, ports[:1], cfgs[:2]) == nil {
		t.Fatal("too little port storage accepted")
	}
}

func TestPortsNoAllocations(t *testing.T) {
	var rx, tx [128]byte
	mock := &mockUSBController{speed: usb.HighSpeed}
	_, ports := newTwoPorts(t, mock, [2]PortConfig{
		{Name: "stdio", RXBuffer: rx[:], TXBuffer: tx[:]},
		{Name: "debug"},
	})
	configure(mock)
	setLineState(mock, 0, 0x01)
	var buf [8]byte
	allocs := testing.AllocsPerRun(100, func() {
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x80, Request: 0x06, Value: 0x0200, Length: 255})
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x80, Request: 0x06, Value: 0x0700, Length: 255})
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x80, Request: 0x06, Value: 0x0304, Length: 255})
		mock.cb.OnTransferComplete(mock.cb.Context, 2, false, rx[:4])
		_, _ = ports[0].Read(buf[:])
		_, _ = ports[0].WriteString("ok")
		mock.cb.OnTransferComplete(mock.cb.Context, 2, true, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations, got %v", allocs)
	}
}

func TestPortWriteTimeoutDropsWhenHostStalled(t *testing.T) {
	var tx [16]byte
	mock := &mockUSBController{speed: usb.HighSpeed}
	_, ports := newTwoPorts(t, mock, [2]PortConfig{
		{Name: "stdio"},
		{Name: "debug", TXBuffer: tx[:], WriteTimeout: 5 * time.Millisecond},
	})
	configure(mock)
	setLineState(mock, 2, 0x01) // DTR asserted, but host never completes EP4 IN

	payload := bytes.Repeat([]byte("x"), 128)
	start := time.Now()
	n, err := ports[1].Write(payload)
	elapsed := time.Since(start)
	if err != nil || n != len(payload) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(payload))
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("stalled Write blocked for %v", elapsed)
	}

	// While stalled, subsequent writes drop immediately without waiting again.
	start = time.Now()
	if _, err := ports[1].WriteString("fast drop while stalled"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 3*time.Millisecond {
		t.Fatalf("subsequent stalled WriteString waited %v, want immediate drop", d)
	}

	// Once the host drains EP4 IN, the port unstalls and transmits again.
	mock.cb.OnTransferComplete(mock.cb.Context, 4, true, nil)
	mock.cb.OnTransferComplete(mock.cb.Context, 4, true, nil)
	mock.sentLen = 0
	if _, err := ports[1].WriteString("resumed"); err != nil {
		t.Fatal(err)
	}
	if string(mock.sentBuf[:mock.sentLen]) != "resumed" {
		t.Fatalf("after unstall sent %q, want \"resumed\"", mock.sentBuf[:mock.sentLen])
	}
}
