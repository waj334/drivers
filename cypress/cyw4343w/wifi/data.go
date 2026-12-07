package wifi

import (
	"net/device"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal"
)

const (
	ethernetHeaderLength = 14

	// Interface (bsscfg) indices.
	staInterface = 0
	apInterface  = 1
	maxInterface = 2
)

// SetRxCallback registers a function that will be called when an Ethernet frame
// is received on the station (primary) interface. The frame passed to fn is a
// raw Ethernet frame (dest MAC | src MAC | ethertype | payload) and must be
// released by calling frame.Release once it has been consumed.
//
// The callback runs on the goroutine that polls the driver. It must not block
// and must not call back into the driver.
func (c *Cyw4343w[BusT, CacheT]) SetRxCallback(fn func(frame device.RxFrame)) {
	c.ifaces[staInterface].rxCallback = fn
}

// processData handles incoming data frames from SDPCM channel 2.
func (c *Cyw4343w[BusT, CacheT]) processData(handle BufferHandle) error {
	if len(handle.Data) < bcdHeaderLength {
		handle.Close()
		return nil
	}

	// Parse the BCD header to find where the Ethernet frame begins.
	header := (*bcdHeaderType)(unsafe.Pointer(&handle.Data[0]))
	offset := bcdHeaderLength + int(header.dataOffset)*4
	index := int(header.flags2 & bdcFlag2IfMask)

	if offset+ethernetHeaderLength > len(handle.Data) || index >= maxInterface {
		handle.Close()
		return nil
	}

	callback := c.ifaces[index].rxCallback
	if callback == nil {
		handle.Close()
		return nil
	}

	frame := device.RxFrame{
		Data:         handle.Data[offset:],
		ReleaseFn:    handle.release,
		ReleaseOwner: handle.owner,
		ReleaseSlot:  handle.slot,
		ReleaseGen:   handle.gen,
	}

	if c.debug {
		debugLogRxFrame(index, frame.Data)
	}

	callback(frame)
	return nil
}

// SendEthernet transmits a raw Ethernet frame on the station (primary)
// interface.
func (c *Cyw4343w[BusT, CacheT]) SendEthernet(frame []byte) error {
	return c.sendEthernet(staInterface, frame)
}

func (c *Cyw4343w[BusT, CacheT]) sendEthernet(index uint8, frame []byte) error {
	if len(frame) < ethernetHeaderLength {
		return hal.ErrInvalidBuffer
	}

	// SDPCM data frames carry 2 bytes of alignment padding between the 12-byte
	// SDPCM header and the 4-byte BDC header (headerLength = 14) so the 14-byte
	// Ethernet header ends on a 4-byte boundary.
	const sdpcmDataPad = 2

	totalLen := uint16(sdpcmHeaderLength) + sdpcmDataPad + bcdHeaderLength + uint16(len(frame))
	if uintptr(totalLen) > c.txPool.SlotSize() {
		return hal.ErrInvalidBuffer
	}

	if c.debug {
		debugLogTxFrame(index, frame, c.txSeq, c.txMax)
	}

	buf := c.txPool.Get()
	if buf == nil {
		return errPoolExhausted
	}
	pkt := buf[:totalLen]

	// Build the payload before taking the bus so the critical section only
	// covers sequencing and the transfer itself.
	const bdcOff = int(sdpcmHeaderLength) + sdpcmDataPad
	pkt[sdpcmHeaderLength+0] = 0
	pkt[sdpcmHeaderLength+1] = 0
	pkt[bdcOff+0] = bdcFlagVersion // flags: BDC protocol version 2
	pkt[bdcOff+1] = 0              // priority: best effort
	pkt[bdcOff+2] = index          // flags2: interface index
	pkt[bdcOff+3] = 0              // data offset
	copy(pkt[bdcOff+bcdHeaderLength:], frame)

	c.iovarMutex.Lock()

	c.mutex.Lock()
	err := c.busWake()
	c.mutex.Unlock()
	if err == nil {
		err = c.waitForFlowControl()
	}
	if err == nil {
		err = c.waitForCredits()
	}
	if err != nil {
		c.iovarMutex.Unlock()
		c.txPool.Put(buf)
		if c.debug {
			debugLogErr("[TX] not sent: ", err)
		}
		return err
	}

	c.mutex.Lock()
	header := (*sdpcmHeaderType)(unsafe.Pointer(&buf[0]))
	*header = sdpcmHeaderType{
		frameTag: [2]uint16{
			totalLen,
			^totalLen,
		},
		sdpcmSwHeaderType: sdpcmSwHeaderType{
			sequence:        c.txSeq,
			channelAndFlags: dataHeader,
			headerLength:    uint8(sdpcmHeaderLength + sdpcmDataPad),
		},
	}
	c.txSeq++

	c.txPool.PrepareTx(pkt)
	err = c.bus.writeBytes(wlanFunction, 0, pkt)
	c.mutex.Unlock()
	c.iovarMutex.Unlock()

	// Release the buffer back to the pool.
	c.txPool.Put(buf)

	if c.debug && err != nil {
		debugLogErr("[TX] write error: ", err)
	}
	return err
}
