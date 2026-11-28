package wifi

import (
	"fmt"
	"net"
	"os"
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
func (c *Cyw4343w[HostT, CacheT]) SetRxCallback(fn func(frame net.RxFrame)) {
	c.ifaces[staInterface].rxCallback = fn
}

// processData handles incoming data frames from SDPCM channel 2.
func (c *Cyw4343w[HostT, CacheT]) processData(handle BufferHandle) error {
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

	frame := net.RxFrame{
		Data:    handle.Data[offset:],
		Release: handle.Close,
	}

	if c.debug {
		fmt.Fprintf(os.Stdout, "[RX] if=%d len=%d dst=%02x:%02x:%02x:%02x:%02x:%02x src=%02x:%02x:%02x:%02x:%02x:%02x type=%02x%02x\n",
			index, len(frame.Data),
			frame.Data[0], frame.Data[1], frame.Data[2], frame.Data[3], frame.Data[4], frame.Data[5],
			frame.Data[6], frame.Data[7], frame.Data[8], frame.Data[9], frame.Data[10], frame.Data[11],
			frame.Data[12], frame.Data[13])
	}

	callback(frame)
	return nil
}

// SendEthernet transmits a raw Ethernet frame on the station (primary)
// interface.
func (c *Cyw4343w[HostT, CacheT]) SendEthernet(frame []byte) error {
	return c.sendEthernet(staInterface, frame)
}

func (c *Cyw4343w[HostT, CacheT]) sendEthernet(index uint8, frame []byte) error {
	if len(frame) < ethernetHeaderLength {
		return hal.ErrInvalidBuffer
	}

	totalLen := uint16(sdpcmHeaderLength) + bcdHeaderLength + uint16(len(frame))
	if uintptr(totalLen) > c.txPool.SlotSize() {
		return hal.ErrInvalidBuffer
	}

	if c.debug {
		fmt.Fprintf(os.Stdout, "[TX] if=%d len=%d dst=%02x:%02x:%02x:%02x:%02x:%02x src=%02x:%02x:%02x:%02x:%02x:%02x type=%02x%02x seq=%d max=%d\n",
			index, len(frame),
			frame[0], frame[1], frame[2], frame[3], frame[4], frame[5],
			frame[6], frame[7], frame[8], frame[9], frame[10], frame[11],
			frame[12], frame[13],
			c.txSeq, c.txMax)
	}

	buf := c.txPool.Get()
	if buf == nil {
		return errPoolExhausted
	}
	pkt := buf[:totalLen]

	// Build the payload before taking the bus so the critical section only
	// covers sequencing and the transfer itself.
	pkt[sdpcmHeaderLength+0] = bdcFlagVersion // flags: BDC protocol version 2
	pkt[sdpcmHeaderLength+1] = 0              // priority: best effort
	pkt[sdpcmHeaderLength+2] = index          // flags2: interface index
	pkt[sdpcmHeaderLength+3] = 0              // data offset
	copy(pkt[sdpcmHeaderLength+bcdHeaderLength:], frame)

	c.iovarMutex.Lock()

	err := c.busWake()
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
			fmt.Fprintf(os.Stdout, "[TX] not sent: %s\n", err.Error())
		}
		return err
	}

	header := (*sdpcmHeaderType)(unsafe.Pointer(&buf[0]))
	*header = sdpcmHeaderType{
		frameTag: [2]uint16{
			totalLen,
			^totalLen,
		},
		sdpcmSwHeaderType: sdpcmSwHeaderType{
			sequence:        c.txSeq,
			channelAndFlags: dataHeader,
			headerLength:    uint8(sdpcmHeaderLength),
		},
	}
	c.txSeq++

	c.txPool.PrepareTx(pkt)
	err = c.write(ioTransfer(pkt))
	c.iovarMutex.Unlock()

	// Release the buffer back to the pool.
	c.txPool.Put(buf)

	if c.debug && err != nil {
		fmt.Fprintf(os.Stdout, "[TX] write error: %s\n", err.Error())
	}
	return err
}
