package bootloader

import (
	"testing"

	"pkg.si-go.dev/chip/core/hal/usb"
)

type stubUSB struct {
	cb      usb.DeviceCallbacks
	stopped bool
}

func (s *stubUSB) SetCallbacks(cb usb.DeviceCallbacks) { s.cb = cb }
func (s *stubUSB) Start() error                        { return nil }
func (s *stubUSB) Stop()                               { s.stopped = true }
func (s *stubUSB) SetAddress(uint8)                    {}
func (s *stubUSB) EnableSOF(bool)                      {}
func (s *stubUSB) ConfigureEndpoint(uint8, usb.EndpointType, bool, bool, uint16) {
}
func (s *stubUSB) ArmOut(uint8)                {}
func (s *stubUSB) Send(uint8, []byte, bool)    {}
func (s *stubUSB) SendZLP(uint8)               {}
func (s *stubUSB) Stall(uint8)                 {}
func (s *stubUSB) Speed() usb.Speed            { return usb.FullSpeed }
func (s *stubUSB) SerialNumber(dst []byte) int { return copy(dst, "0123456789ABCDEF") }

func TestEnableAutoResetPassesMagic(t *testing.T) {
	ctrl := &stubUSB{}
	var gotMagic uint32

	_, err := EnableAutoReset(ctrl, Config{
		VendorID:  0x239A,
		ProductID: 0x800B,
		ResetFunc: func(magic uint32) {
			gotMagic = magic
		},
	})
	if err != nil {
		t.Fatalf("EnableAutoReset failed: %v", err)
	}

	ctrl.cb.OnBusReset(ctrl.cb.Context)
	ctrl.cb.OnSetup(ctrl.cb.Context, usb.SetupPacket{RequestType: 0x00, Request: 0x09, Value: 1})
	ctrl.cb.OnTransferComplete(ctrl.cb.Context, 0, true, nil)

	// Set 1200 baud while DTR is 0 -> triggers ResetFunc(SAMBAMagic) on Status IN ZLP completion.
	ctrl.cb.OnSetup(ctrl.cb.Context, usb.SetupPacket{RequestType: 0x21, Request: 0x20, Length: 7})
	ctrl.cb.OnTransferComplete(ctrl.cb.Context, 0, false, []byte{0xB0, 0x04, 0x00, 0x00, 0x00, 0x00, 0x08})
	ctrl.cb.OnTransferComplete(ctrl.cb.Context, 0, true, nil)

	if gotMagic != SAMBAMagic || !ctrl.stopped {
		t.Fatalf("expected magic 0x%08x and stopped=true, got 0x%08x stopped=%v", SAMBAMagic, gotMagic, ctrl.stopped)
	}
}
