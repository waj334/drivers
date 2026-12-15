package cdc

import (
	"io"
	"testing"

	"pkg.si-go.dev/chip/core/hal/uart"
	"pkg.si-go.dev/chip/core/hal/usb"
)

var (
	_ io.ReadWriter   = (*Device[*mockUSBController])(nil)
	_ io.StringWriter = (*Device[*mockUSBController])(nil)
)

var _ uart.UART = (*Device[*mockUSBController])(nil)

type mockUSBController struct {
	cb         usb.DeviceCallbacks
	started    bool
	stopped    bool
	addr       uint8
	sofEnabled bool
	sentBuf    [512]byte
	sentLen    int
	zlpCount   int
	speed      usb.Speed
	stallCount int
	lastSendEP uint8
	epSizes    [16]uint16
}

func (m *mockUSBController) SetCallbacks(cb usb.DeviceCallbacks) { m.cb = cb }
func (m *mockUSBController) Start() error                        { m.started = true; return nil }
func (m *mockUSBController) Stop()                               { m.stopped = true }
func (m *mockUSBController) SetAddress(addr uint8)               { m.addr = addr }
func (m *mockUSBController) EnableSOF(enabled bool)              { m.sofEnabled = enabled }
func (m *mockUSBController) ConfigureEndpoint(ep uint8, _ usb.EndpointType, _, _ bool, mps uint16) {
	m.epSizes[ep] = mps
}
func (m *mockUSBController) ArmOut(uint8) {}
func (m *mockUSBController) Send(ep uint8, data []byte, _ bool) {
	m.lastSendEP = ep
	m.sentLen = copy(m.sentBuf[:], data)
}
func (m *mockUSBController) SendZLP(uint8)    { m.zlpCount++ }
func (m *mockUSBController) Stall(uint8)      { m.stallCount++ }
func (m *mockUSBController) Speed() usb.Speed { return m.speed }
func (m *mockUSBController) SerialNumber(dst []byte) int {
	return copy(dst, "DEADBEEF01234567")
}

func TestCDC1200BaudAutoResetTouch(t *testing.T) {
	mock := &mockUSBController{}
	resetCalled := false

	dev := New(mock, Config{
		VendorID:  0x239A,
		ProductID: 0x800B,
		On1200BaudTouch: func() {
			resetCalled = true
		},
	})
	if err := dev.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Bus reset -> SET_ADDRESS(5) -> SET_CONFIGURATION(1).
	mock.cb.OnBusReset(mock.cb.Context)
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x05, Value: 5})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)
	if mock.addr != 5 {
		t.Fatalf("expected USB address 5, got %d", mock.addr)
	}
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x09, Value: 1})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)

	// Host opens port at 1200 baud with DTR=1 -> must NOT reset yet.
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetControlLineState, Value: 0x01})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetLineCoding, Length: 7})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, false, []byte{0xB0, 0x04, 0x00, 0x00, 0x00, 0x00, 0x08}) // 1200 8N1
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)
	if resetCalled {
		t.Fatal("unexpected reset while DTR is still asserted")
	}

	// Host clears DTR (Value=0x00) while at 1200 baud -> resets right after Status IN ZLP completes.
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetControlLineState, Value: 0x00})
	if resetCalled {
		t.Fatal("reset fired before Status IN ZLP completed")
	}
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)
	if !resetCalled || !mock.stopped {
		t.Fatalf("expected On1200BaudTouch and controller Stop(), got resetCalled=%v stopped=%v", resetCalled, mock.stopped)
	}
}

func TestCDCStaticBuffersReadWrite(t *testing.T) {
	var (
		rxBacking [128]byte
		txBacking [128]byte
		dev       Device[*mockUSBController]
	)
	mock := &mockUSBController{}
	dev.Init(mock, Config{
		RXBuffer: rxBacking[:],
		TXBuffer: txBacking[:],
	})
	_ = dev.Start()

	mock.cb.OnBusReset(mock.cb.Context)
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x09, Value: 1})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)
	mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetControlLineState, Value: 0x01})
	mock.cb.OnTransferComplete(mock.cb.Context, 0, true, nil)

	// Simulate incoming Bulk OUT packet on EP2.
	mock.cb.OnTransferComplete(mock.cb.Context, epData, false, []byte("ping"))
	var readBuf [8]byte
	n, err := dev.Read(readBuf[:])
	if err != nil || string(readBuf[:n]) != "ping" {
		t.Fatalf("Read() = (%d, %q, %v), want \"ping\"", n, readBuf[:n], err)
	}

	// Write outgoing response over Bulk IN EP2.
	if _, err := dev.WriteString("pong"); err != nil {
		t.Fatalf("WriteString failed: %v", err)
	}
	if string(mock.sentBuf[:mock.sentLen]) != "pong" {
		t.Fatalf("lastSent = %q, want \"pong\"", mock.sentBuf[:mock.sentLen])
	}

	// Verify 0 heap allocations across SETUP, OUT, Read, and WriteString.
	allocs := testing.AllocsPerRun(100, func() {
		mock.cb.OnBusReset(mock.cb.Context)
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x80, Request: 0x06, Value: 0x0100, Length: 18})
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x09, Value: 1})
		mock.cb.OnSetup(mock.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: reqSetControlLineState, Value: 0x01})
		mock.cb.OnTransferComplete(mock.cb.Context, epData, false, rxBacking[:4])
		_, _ = dev.Read(readBuf[:])
		_, _ = dev.WriteString("ok")
		mock.cb.OnTransferComplete(mock.cb.Context, epData, true, nil)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations with static buffers, got %v", allocs)
	}
}
