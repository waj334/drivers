package wifi

import (
	"fmt"
	"os"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal"
)

const (
	sdpcmHeaderLength                  = unsafe.Sizeof(sdpcmHeaderType{})
	cdcGet            sdpcmCommandType = 0x00
	cdcSet            sdpcmCommandType = 0x02
)

type sdpcmCommandType uint32

type sdpcmHeaderType struct {
	frameTag [2]uint16
	sdpcmSwHeaderType
}

type sdpcmSwHeaderType struct {
	sequence            uint8
	channelAndFlags     uint8
	nextLength          uint8
	headerLength        uint8
	wirelessFlowControl uint8
	busDataCredit       uint8
	_                   [2]uint8
}

// updateCredit consumes the SDPCM software header of a received frame. data
// must hold at least the 12-byte SDPCM header (frame tag included).
func (c *Cyw4343w[HostT, CacheT]) updateCredit(data []byte) {
	if len(data) < int(sdpcmHeaderLength) {
		return
	}

	channelAndFlags := data[5]
	flowControl := data[8]
	credit := data[9]

	if channelAndFlags&0x0F < 3 {
		txSeqMax := credit
		oldMax := c.txMax
		if txSeqMax-c.txSeq > 0x40 {
			txSeqMax = c.txSeq + 2
		}
		c.txMax = txSeqMax
		if txSeqMax != oldMax && c.debug {
			fmt.Fprintf(os.Stdout, "[CREDIT] update: seq=%d oldMax=%d newMax=%d\n", c.txSeq, oldMax, txSeqMax)
		}
	}

	c.flowControl = flowControl
}

// hasCredit reports whether the firmware has granted at least one more TX
// sequence number. A window with the top bit set means the sequence number has
// run past the credit limit.
func (c *Cyw4343w[HostT, CacheT]) hasCredit() bool {
	window := c.txMax - c.txSeq
	return window != 0 && window&0x80 == 0
}

// waitForCredits waits until a TX credit is available, servicing the bus while
// waiting so credit updates are received.
func (c *Cyw4343w[HostT, CacheT]) waitForCredits() error {
	if c.hasCredit() {
		return nil
	}

	if c.debug {
		fmt.Fprintf(os.Stdout, "[CREDIT] waiting: seq=%d max=%d\n", c.txSeq, c.txMax)
	}

	deadline := time.Now().Add(defaultTimeout)
	for !c.hasCredit() {
		if time.Now().After(deadline) {
			if c.debug {
				fmt.Fprintf(os.Stdout, "[CREDIT] TIMEOUT: seq=%d max=%d\n", c.txSeq, c.txMax)
			}
			return ErrTimeout
		}
		c.service()
	}
	return nil
}

// waitForFlowControl waits until the firmware lifts data flow control.
func (c *Cyw4343w[HostT, CacheT]) waitForFlowControl() error {
	if c.flowControl == 0 {
		return nil
	}

	deadline := time.Now().Add(defaultTimeout)
	for c.flowControl != 0 {
		if time.Now().After(deadline) {
			return ErrFlowControlled
		}
		c.service()
	}
	return nil
}

func (c *Cyw4343w[HostT, CacheT]) processRxPacket(handle BufferHandle) error {
	if len(handle.Data) < int(sdpcmHeaderLength) {
		handle.Close()
		return hal.ErrInvalidBuffer
	}

	header := *((*sdpcmHeaderType)(unsafe.Pointer(&handle.Data[0])))

	// Extract the total SDPCM packet size from the first two frametag bytes.
	size := header.frameTag[0]

	// Check that the second two frametag bytes are the binary inverse of the size.
	if header.frameTag[1] != ^size {
		handle.Close()
		return hal.ErrInvalidBuffer
	}

	// Check whether the packet is big enough to contain the SDPCM header OR if it is too big to handle.
	if size < uint16(sdpcmHeaderLength) || int(size) > len(handle.Data) {
		handle.Close()
		return hal.ErrInvalidBuffer
	}

	// Every frame carries credit and flow control state, including the
	// header-only ones.
	c.updateCredit(handle.Data)

	if size == uint16(sdpcmHeaderLength) {
		// This is a flow control packet with no data.
		handle.Close()
		return nil
	}

	// Use the header_length field as the data offset — the firmware may include
	// extension headers or padding beyond the fixed 12-byte SDPCM header.
	dataOffset := uint16(header.headerLength)
	if dataOffset < uint16(sdpcmHeaderLength) {
		dataOffset = uint16(sdpcmHeaderLength)
	}
	if dataOffset >= size {
		handle.Close()
		return nil
	}

	ch := header.channelAndFlags & 0x0F
	packet := BufferHandle{
		Data:    handle.Data[dataOffset:size],
		release: handle.release,
	}

	switch ch {
	case controlHeader:
		return c.processIoctl(packet)
	case dataHeader:
		return c.processData(packet)
	case asynceventHeader:
		if c.debug {
			fmt.Fprintf(os.Stdout, "[POLL] rx async event, len=%d\n", size)
		}
		return c.processAsync(packet)
	default:
		if c.debug {
			fmt.Fprintf(os.Stdout, "[POLL] rx unknown channel=%d, len=%d\n", ch, size)
		}
		packet.Close()
		return nil
	}
}
