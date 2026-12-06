package wifi

// Bus is the host interface the driver reaches the chip through: SDIO
// (SDIOBus) or gSPI (SPIBus). Both expose the same three functions, bus
// control (F0), backplane (F1) and WLAN data (F2), and differ in how
// registers are addressed, how frames are sized and how the bus is brought
// up. Its methods are unexported: use NewSDIOBus or NewSPIBus.
type Bus interface {
	// init brings the bus up far enough to reach F0 and F1.
	init() error

	// enableWLAN enables F2 and the bus interrupts once the ALP clock runs.
	enableWLAN() error

	// chipIDAddress returns the backplane address of the chip ID register.
	chipIDAddress() (uint32, error)

	// readValue and writeValue access a 1..4 byte register of a function.
	readValue(function busFunctionType, address uint32, length uint8) (uint32, error)
	writeValue(function busFunctionType, address uint32, length uint8, value uint32) error

	// readBytes and writeBytes move a block of data to or from a function.
	readBytes(function busFunctionType, address uint32, data []byte) error
	writeBytes(function busFunctionType, address uint32, data []byte) error

	// wlanReady reports whether F2 is ready to transfer frames.
	wlanReady() (bool, error)

	// pendingInterrupts reads and clears the bus-level interrupt state and
	// reports whether it flags a frame waiting in F2.
	pendingInterrupts() (bool, error)

	// frameLength returns the length of the next F2 frame when the bus
	// reports it (gSPI), with known set; 0 means no frame is pending. SDIO
	// does not report it: the driver reads the frame tag instead.
	frameLength() (length uint32, known bool, err error)

	// abortRead discards the rest of the F2 frame being read.
	abortRead()

	// saveRestore applies the bus-specific part of enabling save/restore.
	saveRestore() error

	// sleepPullUps reports whether to set the F1 pull-up register to put
	// the unused bus block to sleep after bring-up.
	sleepPullUps() bool
}
