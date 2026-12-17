package bootloader

import (
	"pkg.si-go.dev/chip/core/hal/usb"
	"pkg.si-go.dev/drivers/usb/cdc"
)

const (
	// SAMBAMagic is the double-tap bootloader magic word used by Arduino SAM-BA
	// (BOSSA) bootloaders on SAMD21/SAMx5x and DFU bootloaders on Arduino GIGA/Portenta.
	SAMBAMagic uint32 = 0x07738135

	// UF2Magic is the double-tap bootloader magic word used by Adafruit UF2
	// bootloaders on SAMD21/SAMx5x/nRF52 boards.
	UF2Magic uint32 = 0xF01669EF
)

// Config configures a USB CDC ACM virtual serial port with 1200-bps bootloader auto-reset.
type Config struct {
	VendorID     uint16
	ProductID    uint16
	Manufacturer string
	Product      string
	Serial       string

	// Magic selects the bootloader magic word written before system reset.
	// When zero, defaults to UF2Magic (0xF01669EF) for Adafruit (0x239A) and
	// Seeed Studio (0x2886) bootloaders, and SAMBAMagic (0x07738135) otherwise.
	Magic uint32

	// Optional caller-supplied backing buffers (e.g. slices of global fixed-size
	// power-of-two arrays such as [256]byte) for zero-allocation USB serial I/O.
	RXBuffer []byte
	TXBuffer []byte

	// ResetFunc optionally overrides the platform's default ResetToBootloader(magic)
	// implementation (for custom boards or host unit tests).
	ResetFunc func(magic uint32)
}

func resetSAMBA() {
	ResetToBootloader(SAMBAMagic)
}

func resetUF2() {
	ResetToBootloader(UF2Magic)
}

func customTouchHandler(resetFn func(uint32), magic uint32) func() {
	if resetFn == nil {
		resetFn = ResetToBootloader
	}
	return func() {
		resetFn(magic)
	}
}

// InitAutoReset initializes dev in-place (such as a package-level global cdc.Device)
// and starts the USB CDC ACM endpoint with 1200-bps bootloader auto-reset.
func InitAutoReset[ControllerT usb.DeviceController](dev *cdc.Device[ControllerT], ctrl ControllerT, cfg Config) error {
	magic := cfg.Magic
	if magic == 0 {
		if cfg.VendorID == 0x239A || cfg.VendorID == 0x2886 {
			magic = UF2Magic
		} else {
			magic = SAMBAMagic
		}
	}
	clearBootloaderMagic(magic)

	var touchFn func()
	if cfg.ResetFunc == nil && magic == SAMBAMagic {
		touchFn = resetSAMBA
	} else if cfg.ResetFunc == nil && magic == UF2Magic {
		touchFn = resetUF2
	} else {
		touchFn = customTouchHandler(cfg.ResetFunc, magic)
	}

	dev.Init(ctrl, cdc.Config{
		VendorID:        cfg.VendorID,
		ProductID:       cfg.ProductID,
		Manufacturer:    cfg.Manufacturer,
		Product:         cfg.Product,
		Serial:          cfg.Serial,
		RXBuffer:        cfg.RXBuffer,
		TXBuffer:        cfg.TXBuffer,
		On1200BaudTouch: touchFn,
	})
	return dev.Start()
}

// EnableAutoReset allocates and starts a USB CDC ACM endpoint on ctrl that
// automatically resets into the board's bootloader on a 1200-bps DTR touch.
// For zero heap allocations, declare a global cdc.Device and call InitAutoReset.
func EnableAutoReset[ControllerT usb.DeviceController](ctrl ControllerT, cfg Config) (*cdc.Device[ControllerT], error) {
	dev := &cdc.Device[ControllerT]{}
	if err := InitAutoReset(dev, ctrl, cfg); err != nil {
		return nil, err
	}
	return dev, nil
}
