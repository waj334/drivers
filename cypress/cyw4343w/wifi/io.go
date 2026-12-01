package wifi

import (
	"cache"
	"encoding/binary"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal/sdio"
)

const (
	// initialRead is the number of bytes read to obtain the frame tag.
	initialRead = 4

	// maxFramesPerPoll bounds how many frames a single Poll drains.
	maxFramesPerPoll = 32
)

func ioTransfer(data []byte) DataTransfer {
	return DataTransfer{
		Data:     data,
		Address:  0,
		Function: uint32(wlanFunction),
	}
}

// abortRead sends an I/O abort to terminate a failed SDIO transfer on F2.
func (c *Cyw4343w[HostT, CacheT]) abortRead() {
	// Write to the CCCR I/O Abort register to abort the current F2 operation.
	_ = c.writeRegisterValue(busFunction, sdiodCccrIoabort, 1, uint32(wlanFunction))

	// Also set the read frame terminate bit in the frame control register.
	_ = c.writeRegisterValue(backplaneFunction, sdioFrameControl, 1, sfcRfTerm)
}

// Poll services the WLAN chip: it reads every pending frame and dispatches
// IOCTL responses, data frames and asynchronous events. It is safe to call
// from a dedicated goroutine; driver calls that wait on the firmware also poll
// on their own when no other goroutine is polling.
func (c *Cyw4343w[HostT, CacheT]) Poll() error {
	c.mutex.Lock()
	err := c.poll()
	c.mutex.Unlock()
	return err
}

func (c *Cyw4343w[HostT, CacheT]) poll() error {
	if !c.busIsUp {
		return nil
	}

	// Ensure the bus is awake before polling.
	if err := c.busWake(); err != nil {
		return err
	}

	// Check if the interrupt indicated there is a packet to read.
	available, err := c.packetAvailableToRead()
	if err != nil {
		return err
	}

	if !available {
		return nil
	}

	for i := 0; i < maxFramesPerPoll; i++ {
		more, err := c.receiveOnePacket()
		if err != nil {
			if c.debug {
				debugLogErr("[POLL] receiveOnePacket error: ", err)
			}
			return err
		}
		if !more {
			break
		}
	}

	return nil
}

// readFrame reads one SDPCM frame from F2. more is false when the firmware had
// no further frame queued.
func (c *Cyw4343w[HostT, CacheT]) readFrame() (handle BufferHandle, more bool, err error) {
	// Check that the WLAN backplane is up before continuing.
	up, err := c.ensureBackplaneUp()
	if err != nil || !up {
		return BufferHandle{}, false, err
	}

	// Large enough for the frame tag plus the SDPCM software header. Kept as a
	// field so it is not placed on a (possibly non-DMA-capable) stack.
	hdr := c.rxHeader[:]
	for i := range hdr {
		hdr[i] = 0
	}

	// Read the frame header and verify validity.
	err = c.read(ioTransfer(hdr[:initialRead]))
	if err != nil {
		c.abortRead()
		return BufferHandle{}, false, err
	}

	length := binary.LittleEndian.Uint16(hdr[0:2])
	lengthCheck := binary.LittleEndian.Uint16(hdr[2:4])

	if (length|lengthCheck == 0) || (length^lengthCheck != 0xFFFF) {
		// No frame pending.
		return BufferHandle{}, false, nil
	}

	if length < uint16(sdpcmHeaderLength) {
		c.abortRead()
		return BufferHandle{}, true, nil
	}

	if length == uint16(sdpcmHeaderLength) {
		// Header-only frame carrying credit/flow-control state.
		err = c.read(ioTransfer(hdr[initialRead:sdpcmHeaderLength]))
		if err != nil {
			c.abortRead()
			return BufferHandle{}, false, err
		}
		c.updateCredit(hdr)
		return BufferHandle{}, true, nil
	}

	var data []byte
	if uintptr(length) <= c.rxPool.SlotSize() {
		data = c.rxPool.Get()
	}

	if data == nil {
		// Either too large or no buffer is free. Drain the SDPCM header so the
		// credit state is not lost, then discard the rest of the frame.
		err = c.read(ioTransfer(hdr[initialRead:sdpcmHeaderLength]))
		if err == nil {
			c.updateCredit(hdr)
		}
		c.abortRead()
		if c.debug {
			debugLogU32("[POLL] dropped rx frame len=", uint32(length), " (no buffer)\n")
		}
		return BufferHandle{}, true, nil
	}

	// Copy data that was already read.
	n := copy(data, hdr[:initialRead])

	// Read the rest of the data.
	rest := data[n:length]
	c.rxPool.CompleteRx(rest)
	err = c.read(ioTransfer(rest))
	if err != nil {
		c.rxPool.Put(data)
		c.abortRead()
		return BufferHandle{}, false, err
	}
	c.rxPool.CompleteRx(rest)

	slotPtr := unsafe.Pointer(&data[0])
	idx := c.rxPool.SlotIndex(slotPtr)
	var gen uint32
	if idx < uintptr(len(c.rxSlotGen)) {
		gen = c.rxSlotGen[idx].Add(1)
	}
	return BufferHandle{
		Data:    data[:length],
		release: releaseRxSlot[HostT, CacheT],
		owner:   unsafe.Pointer(c),
		slot:    slotPtr,
		gen:     gen,
	}, true, nil
}

func releaseRxSlot[HostT sdio.Host, CacheT cache.CacheOps](owner, slot unsafe.Pointer, gen uint32) {
	c := (*Cyw4343w[HostT, CacheT])(owner)
	idx := c.rxPool.SlotIndex(slot)
	if idx < uintptr(len(c.rxSlotGen)) {
		if !c.rxSlotGen[idx].CompareAndSwap(gen, gen+1) {
			return
		}
	}
	c.rxPool.PutSlot(slot)
}

func (c *Cyw4343w[HostT, CacheT]) receiveOnePacket() (bool, error) {
	handle, more, err := c.readFrame()
	if err != nil {
		return false, err
	}

	if len(handle.Data) == 0 {
		return more, nil
	}

	// Process the packet. Malformed frames are dropped but do not stop the
	// drain loop.
	if err = c.processRxPacket(handle); err != nil && c.debug {
		debugLogErr("[POLL] dropped malformed frame: ", err)
	}
	return more, nil
}

func (c *Cyw4343w[HostT, CacheT]) packetAvailableToRead() (bool, error) {
	base := sdiodCoreBaseAddress(c.chipId)

	// Check that the WLAN backplane is up before continuing.
	up, err := c.ensureBackplaneUp()
	if err != nil {
		return false, err
	}
	if !up {
		return false, nil
	}

	// Read the interrupt status.
	irqStatus, err := c.readBackplaneValue(base+0x20, 4)
	if err != nil {
		return false, err
	}

	if irqStatus&iHmbHostInt != 0 {
		// Read mailbox data and ack that we did so.
		hmbData, err := c.readBackplaneValue(base+0x4C, 4)
		if err == nil && hmbData > 0 {
			// Acknowledge.
			err = c.writeBackplaneValue(base+0x40, 4, smbIntAck)
			if err != nil {
				return false, err
			}
		}

		if hmbData&IHmbDataFwHalt != 0 {
			return false, errFirmwareHalted
		}
	}

	if irqStatus&iHmbSwMask != 0 {
		// Clear the interrupts that are about to be serviced.
		err = c.writeBackplaneValue(base+0x20, 4, irqStatus&iHmbSwMask)
		if err != nil {
			return false, err
		}
	}

	return irqStatus&iHmbSwMask != 0, nil
}
