//go:build nrf52840

package nfca

import (
	"sync"
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/nfct"
	"pkg.si-go.dev/drivers/protocol/nfc/ndef"
	"pkg.si-go.dev/drivers/protocol/nfc/type2"
	"pkg.si-go.dev/drivers/protocol/nfc/type4"
)

var _ ndef.Publisher = (*Device)(nil)

// TagMode selects NFC Forum Type 2 Tag or Type 4A (ISO-DEP) Tag emulation.
type TagMode uint8

const (
	ModeType2  TagMode = 0 // SEL_RES protocol 0x00 (NTAG / Type 2 Tag)
	ModeType4A TagMode = 1 // SEL_RES protocol 0x01 (ISO-DEP / Type 4A Tag)
)

// Config configures the nRF52840 13.56 MHz NFC-A Tag emulator.
type Config struct {
	Mode            TagMode
	Writable        bool
	UID             []byte // Optional 7-byte NFCID1; defaults to nfct.FactoryUID7()
	OnFieldDetected func()
	OnFieldLost     func()
}

// Device binds a Type 2 or Type 4A NDEF Tag state machine to the nRF52840 hardware NFCT peripheral.
type Device struct {
	mu      sync.Mutex
	cfg     Config
	started bool
	t2      type2.Tag
	t4      type4.Tag
	ndefBuf [type4.MaxNDEFSize]byte
}

// New creates a new nRF52840 NFC-A Tag controller.
func New(cfg Config) *Device {
	return &Device{cfg: cfg}
}

// Start encodes records into an NDEF Message, initializes the selected Type 2 or
// Type 4A Tag memory, and arms NRF_NFCT on pins NFC1 (P0.09) and NFC2 (P0.10).
func (d *Device) Start(records []ndef.Record) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	n, err := ndef.EncodeMessage(records, d.ndefBuf[:])
	if err != nil {
		return err
	}

	uid7 := nfct.FactoryUID7()
	if len(d.cfg.UID) == 7 {
		copy(uid7[:], d.cfg.UID)
	}

	var selProto uint8
	if d.cfg.Mode == ModeType4A {
		selProto = 0x01
		if err := d.t4.Init(d.ndefBuf[:n], d.cfg.Writable); err != nil {
			return err
		}
	} else {
		selProto = 0x00
		if err := d.t2.Init(uid7, d.ndefBuf[:n], d.cfg.Writable); err != nil {
			return err
		}
	}

	err = nfct.NFCT.Start(nfct.Config{
		UID:            uid7[:],
		SelResProtocol: selProto,
		Callbacks: nfct.Callbacks{
			Context:         unsafe.Pointer(d),
			OnFieldDetected: onNFCFieldDetected,
			OnFieldLost:     onNFCFieldLost,
			OnRxFrame:       onNFCRxFrame,
		},
	})
	if err != nil {
		return err
	}
	d.started = true
	return nil
}

// Stop disables NRF_NFCT RF field sensing.
func (d *Device) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return
	}
	nfct.NFCT.Stop()
	d.started = false
}

// UpdateRecords replaces the tag's active NDEF message with records.
//
// The message is encoded into scratch storage first. While the tag is
// started, the NFCT interrupt is masked only for the copy into tag memory, so
// a reader never sees a partly written message.
func (d *Device) UpdateRecords(records []ndef.Record) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, err := ndef.EncodeMessage(records, d.ndefBuf[:])
	if err != nil {
		return err
	}
	return d.publishLocked(d.ndefBuf[:n])
}

// SetNDEFMessage replaces the tag's active NDEF message with an already
// encoded message (ndef.Publisher). Like UpdateRecords it is atomic with
// respect to the reader.
func (d *Device) SetNDEFMessage(msg []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.publishLocked(msg)
}

// NDEFMessage copies the tag's current NDEF message, including one a reader
// wrote, into dst (ndef.Publisher).
func (d *Device) NDEFMessage(dst []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		nrf52840.IrqNfct.Disable()
		defer nrf52840.IrqNfct.Enable()
	}
	if d.cfg.Mode == ModeType4A {
		return d.t4.NDEFMessage(dst)
	}
	return d.t2.NDEFMessage(dst)
}

func (d *Device) publishLocked(msg []byte) error {
	if d.started {
		nrf52840.IrqNfct.Disable()
		defer nrf52840.IrqNfct.Enable()
	}
	if d.cfg.Mode == ModeType4A {
		return d.t4.SetNDEFMessage(msg)
	}
	return d.t2.SetNDEFMessage(msg)
}

// UID returns the active 7-byte NFCID1 programmed into NRF_NFCT.
func (d *Device) UID() []byte {
	return nfct.NFCT.UID()
}

// FieldPresent reports whether an external 13.56 MHz NFC reader field is currently energizing the coil.
func (d *Device) FieldPresent() bool {
	return nfct.NFCT.FieldPresent()
}

// Selected reports whether an NFC reader has completed ISO14443-3A anti-collision selection.
func (d *Device) Selected() bool {
	return nfct.NFCT.Selected()
}

func onNFCFieldDetected(ctx unsafe.Pointer) {
	d := (*Device)(ctx)
	if d.cfg.OnFieldDetected != nil {
		d.cfg.OnFieldDetected()
	}
}

func onNFCFieldLost(ctx unsafe.Pointer) {
	d := (*Device)(ctx)
	if d.cfg.Mode == ModeType4A {
		d.t4.ResetSession()
	}
	if d.cfg.OnFieldLost != nil {
		d.cfg.OnFieldLost()
	}
}

func onNFCRxFrame(ctx unsafe.Pointer, rx []byte, txBuf []byte) (int, bool) {
	d := (*Device)(ctx)
	if d.cfg.Mode == ModeType4A {
		return d.t4.HandleCommand(rx, txBuf)
	}
	return d.t2.HandleCommand(rx, txBuf)
}
