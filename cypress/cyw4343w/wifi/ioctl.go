package wifi

import (
	"encoding/binary"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	ioctlCommandHeaderLength = unsafe.Sizeof(ioctlCommandHeaderType{})
	ioctlHeaderLength        = unsafe.Sizeof(ioctlHeaderType{})

	ioctlTimeout = 2 * defaultTimeout
)

// ioctlHeaderType mirrors cdc_header_t.
type ioctlHeaderType struct {
	cmd    uint32
	length uint32
	flags  uint32
	status uint32
}

type ioctlCommandHeaderType struct {
	sdpcmHeaderType
	ioctlHeaderType
}

type ioctlCommandType struct {
	cmd     uint32
	cmdType sdpcmCommandType
	iface   uint32
	name    string // IOVAR name, used for error reporting only.
	data    []byte // Full packet: ioctlCommandHeaderType followed by the payload.
}

// controlBuffer allocates a zeroed, DMA-safe buffer from the control pool that
// can hold an IOCTL header followed by payloadLen bytes. The returned slice is
// rounded up to a multiple of 4 bytes.
func (c *Cyw4343w[HostT, CacheT]) controlBuffer(payloadLen int) ([]byte, func(), error) {
	totalLen := uintptr(roundUp(int(ioctlCommandHeaderLength)+payloadLen, 4))
	if totalLen > c.controlPool.SlotSize() {
		return nil, nil, ErrBadArgument
	}

	slot := c.controlPool.Get()
	if slot == nil {
		return nil, nil, errPoolExhausted
	}

	buf := slot[:totalLen]
	// Leftover bytes from a previous use would corrupt IOVAR names and payloads.
	for i := range buf {
		buf[i] = 0
	}

	released := false
	release := func() {
		if !released {
			released = true
			c.controlPool.Put(slot)
		}
	}
	return buf, release, nil
}

// maxControlPayload returns the largest payload (IOVAR name included) that fits
// in one control pool slot.
func (c *Cyw4343w[HostT, CacheT]) maxControlPayload() int {
	return int(c.controlPool.SlotSize()) - int(ioctlCommandHeaderLength)
}

// ioctl sends a single IOCTL to interface iface. payload is copied into a
// DMA-safe control buffer. bufLen reserves room for a larger GET response; the
// firmware never returns more bytes than the request length.
func (c *Cyw4343w[HostT, CacheT]) ioctl(iface uint32, cmd uint32, set bool, payload []byte, bufLen int) (BufferHandle, error) {
	n := max(len(payload), bufLen)
	buf, release, err := c.controlBuffer(n)
	if err != nil {
		return BufferHandle{}, err
	}
	copy(buf[ioctlCommandHeaderLength:], payload)

	cmdType := cdcGet
	if set {
		cmdType = cdcSet
	}

	resp, err := c.sendIoctl(ioctlCommandType{
		cmd:     cmd,
		cmdType: cmdType,
		iface:   iface,
		data:    buf,
	})
	release()
	return resp, err
}

// iovar sends a GET or SET IOVAR. The request carries name followed by payload;
// bufLen reserves room for the response of a GET.
func (c *Cyw4343w[HostT, CacheT]) iovar(iface uint32, name string, set bool, payload []byte, bufLen int) (BufferHandle, error) {
	nameLen := len(name) + 1
	n := max(nameLen+len(payload), bufLen)
	buf, release, err := c.controlBuffer(n)
	if err != nil {
		return BufferHandle{}, err
	}
	copy(buf[ioctlCommandHeaderLength:], name)
	copy(buf[int(ioctlCommandHeaderLength)+nameLen:], payload)

	cmd := uint32(wlcGetVar)
	cmdType := cdcGet
	if set {
		cmd = wlcSetVar
		cmdType = cdcSet
	}

	resp, err := c.sendIoctl(ioctlCommandType{
		cmd:     cmd,
		cmdType: cmdType,
		iface:   iface,
		name:    name,
		data:    buf,
	})
	release()
	return resp, err
}

func (c *Cyw4343w[HostT, CacheT]) setIoctlU32(iface uint32, cmd uint32, value uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], value)
	resp, err := c.ioctl(iface, cmd, true, b[:], 0)
	resp.Close()
	return err
}

func (c *Cyw4343w[HostT, CacheT]) getIoctlU32(iface uint32, cmd uint32) (uint32, error) {
	resp, err := c.ioctl(iface, cmd, false, nil, 4)
	if err != nil {
		return 0, err
	}
	defer resp.Close()
	if len(resp.Data) < 4 {
		return 0, errInvalidCommand
	}
	return binary.LittleEndian.Uint32(resp.Data), nil
}

func (c *Cyw4343w[HostT, CacheT]) setIoctlBuffer(iface uint32, cmd uint32, data []byte) error {
	resp, err := c.ioctl(iface, cmd, true, data, 0)
	resp.Close()
	return err
}

// getIoctlBuffer performs a GET IOCTL with inout as the request payload and
// copies the response back into inout. It returns the number of bytes copied.
func (c *Cyw4343w[HostT, CacheT]) getIoctlBuffer(iface uint32, cmd uint32, inout []byte) (int, error) {
	resp, err := c.ioctl(iface, cmd, false, inout, len(inout))
	if err != nil {
		return 0, err
	}
	n := copy(inout, resp.Data)
	resp.Close()
	return n, nil
}

func (c *Cyw4343w[HostT, CacheT]) setIovarU32(iface uint32, name string, value uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], value)
	resp, err := c.iovar(iface, name, true, b[:], 0)
	resp.Close()
	return err
}

func (c *Cyw4343w[HostT, CacheT]) getIovarU32(iface uint32, name string) (uint32, error) {
	resp, err := c.iovar(iface, name, false, nil, len(name)+1+4)
	if err != nil {
		return 0, err
	}
	defer resp.Close()
	if len(resp.Data) < 4 {
		return 0, errInvalidCommand
	}
	return binary.LittleEndian.Uint32(resp.Data), nil
}

func (c *Cyw4343w[HostT, CacheT]) setIovarBuffer(iface uint32, name string, data []byte) error {
	resp, err := c.iovar(iface, name, true, data, 0)
	resp.Close()
	return err
}

// setBsscfgIovarU32 sets a "bsscfg:" prefixed IOVAR whose payload is the
// bsscfg index followed by a 32-bit value.
func (c *Cyw4343w[HostT, CacheT]) setBsscfgIovarU32(bss uint32, name string, value uint32) error {
	var b [8]byte
	binary.LittleEndian.PutUint32(b[0:], bss)
	binary.LittleEndian.PutUint32(b[4:], value)
	// bsscfg IOVARs are always addressed to the primary interface; the target
	// BSS is selected by the index in the payload.
	return c.setIovarBuffer(0, "bsscfg:"+name, b[:])
}

func (c *Cyw4343w[HostT, CacheT]) sendIoctl(cmd ioctlCommandType) (BufferHandle, error) {
	if len(cmd.data) < int(ioctlCommandHeaderLength) {
		return BufferHandle{}, errInvalidCommand
	}

	c.iovarMutex.Lock()
	defer c.iovarMutex.Unlock()

	if err := c.busWake(); err != nil {
		return BufferHandle{}, err
	}

	if err := c.waitForCredits(); err != nil {
		return BufferHandle{}, err
	}

	ioctlId := c.requestId() & (cdcfIocIdMask >> cdcfIocIdShift)
	totalLength := uint16(len(cmd.data))
	dataLength := uint32(totalLength) - uint32(ioctlCommandHeaderLength)

	header := (*ioctlCommandHeaderType)(unsafe.Pointer(&cmd.data[0]))
	*header = ioctlCommandHeaderType{
		sdpcmHeaderType: sdpcmHeaderType{
			frameTag: [2]uint16{
				totalLength,
				^totalLength,
			},
			sdpcmSwHeaderType: sdpcmSwHeaderType{
				sequence:        c.txSeq,
				channelAndFlags: controlHeader,
				headerLength:    uint8(sdpcmHeaderLength),
			},
		},
		ioctlHeaderType: ioctlHeaderType{
			cmd:    cmd.cmd,
			length: dataLength,
			flags: ((ioctlId << cdcfIocIdShift) & cdcfIocIdMask) | uint32(cmd.cmdType) |
				((cmd.iface << cdcfIocIfShift) & cdcfIocIfMask),
			status: 0,
		},
	}

	// Arm the response slot before the request can possibly be answered.
	c.ioctlRespMutex.Lock()
	c.ioctlResp.Close()
	c.ioctlResp = BufferHandle{}
	c.ioctlRespReady = false
	atomic.StoreUint32(&c.ioctlWaitId, ioctlId)
	c.ioctlRespMutex.Unlock()

	c.txSeq++

	c.controlPool.PrepareTx(cmd.data)
	err := c.write(ioTransfer(cmd.data))
	if err != nil {
		c.disarmIoctl()
		return BufferHandle{}, err
	}

	deadline := time.Now().Add(ioctlTimeout)
	for {
		c.ioctlRespMutex.Lock()
		if c.ioctlRespReady {
			response := c.ioctlResp
			c.ioctlResp = BufferHandle{}
			c.ioctlRespReady = false
			atomic.StoreUint32(&c.ioctlWaitId, 0)
			c.ioctlRespMutex.Unlock()

			hdr := *(*ioctlHeaderType)(unsafe.Pointer(&response.Data[0]))
			if hdr.flags&cdcfIocError != 0 || int32(hdr.status) != 0 {
				response.Close()
				return BufferHandle{}, &IoctlError{
					Command: cmd.cmd,
					Name:    cmd.name,
					Status:  int32(hdr.status),
				}
			}

			return BufferHandle{
				Data:    response.Data[ioctlHeaderLength:],
				release: response.release,
			}, nil
		}
		c.ioctlRespMutex.Unlock()

		if time.Now().After(deadline) {
			c.disarmIoctl()
			return BufferHandle{}, ErrTimeout
		}

		c.service()
	}
}

// disarmIoctl stops waiting for the in-flight IOCTL response and releases one
// that may have raced in.
func (c *Cyw4343w[HostT, CacheT]) disarmIoctl() {
	c.ioctlRespMutex.Lock()
	atomic.StoreUint32(&c.ioctlWaitId, 0)
	c.ioctlResp.Close()
	c.ioctlResp = BufferHandle{}
	c.ioctlRespReady = false
	c.ioctlRespMutex.Unlock()
}

func (c *Cyw4343w[HostT, CacheT]) processIoctl(handle BufferHandle) error {
	if len(handle.Data) < int(ioctlHeaderLength) {
		handle.Close()
		return nil
	}

	header := *((*ioctlHeaderType)(unsafe.Pointer(&handle.Data[0])))
	id := (header.flags & cdcfIocIdMask) >> cdcfIocIdShift

	c.ioctlRespMutex.Lock()
	if id != 0 && id == atomic.LoadUint32(&c.ioctlWaitId) && !c.ioctlRespReady {
		c.ioctlResp = handle
		c.ioctlRespReady = true
		c.ioctlRespMutex.Unlock()
		return nil
	}
	c.ioctlRespMutex.Unlock()

	// Late response to a request that already timed out; drop it.
	handle.Close()
	return nil
}

// service drives the bus once when no other goroutine is currently polling it,
// otherwise it yields briefly. Every wait loop in the driver uses this so the
// driver works both with and without a dedicated polling goroutine.
func (c *Cyw4343w[HostT, CacheT]) service() {
	if c.mutex.TryLock() {
		_ = c.poll()
		c.mutex.Unlock()
	}
	time.Sleep(time.Millisecond)
}

// SetIoctlValue sends a SET IOCTL with a 32-bit value on the primary interface.
func (c *Cyw4343w[HostT, CacheT]) SetIoctlValue(cmd uint32, value uint32) error {
	return c.setIoctlU32(0, cmd, value)
}

// GetIoctlValue sends a GET IOCTL on the primary interface and returns the
// 32-bit result.
func (c *Cyw4343w[HostT, CacheT]) GetIoctlValue(cmd uint32) (uint32, error) {
	return c.getIoctlU32(0, cmd)
}

// SetIoctlBuffer sends a SET IOCTL with an arbitrary payload on the primary
// interface.
func (c *Cyw4343w[HostT, CacheT]) SetIoctlBuffer(cmd uint32, data []byte) error {
	return c.setIoctlBuffer(0, cmd, data)
}

// GetIoctlBuffer sends a GET IOCTL on the primary interface using inout as the
// request payload and overwrites it with the response.
func (c *Cyw4343w[HostT, CacheT]) GetIoctlBuffer(cmd uint32, inout []byte) (int, error) {
	return c.getIoctlBuffer(0, cmd, inout)
}
