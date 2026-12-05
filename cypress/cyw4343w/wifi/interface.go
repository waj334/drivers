// Package wifi drives the WLAN core of the Cypress/Infineon CYW4343W combo
// chip over SDIO: firmware bring-up, station and soft AP operation, scanning,
// power save, and an Ethernet data path that implements net.NetDevice.
//
// The Bluetooth core is handled by the sibling bluetooth package.
package wifi

import (
	"cache"
	"encoding/binary"
	"net"
	"pool"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/sdio"
)

type busFunctionType uint8

const (
	ioctlTypeGet = 0x00
	ioctlTypeSet = 0x02

	busFunction       busFunctionType = 0
	backplaneFunction busFunctionType = 1
	wlanFunction      busFunctionType = 2

	//defaultTimeout = 500 * time.Millisecond
	defaultTimeout = 5000 * time.Millisecond
	htTimeout      = 2500 * time.Millisecond

	blockSize = 64
)

type Config[HostT sdio.Host, CacheT cache.CacheOps] struct {
	Host     HostT
	Firmware []byte
	Nvram    []byte
	Clm      []byte
	Debug    bool

	// HostWakeOOB enables the chip's out-of-band interrupt: WL_HOST_WAKE
	// (the chip's GPIO0) is driven high while the chip has an interrupt
	// pending for the host. Leave it false to rely on polling only.
	HostWakeOOB bool

	// TransferBuffer, if set, replaces the driver's static buffer for
	// staging 2..63 byte CMD53 transfers and tail blocks. It must hold at
	// least 64 bytes, be 32-byte aligned and lie in memory the host's DMA can
	// reach. Set it when .bss is not DMA-reachable, as on the STM32H747
	// Cortex-M4, whose RAM is D2 SRAM that SDMMC1 cannot access.
	TransferBuffer []byte

	TxPool      *pool.FixedPool[CacheT]
	RxPool      *pool.FixedPool[CacheT]
	ControlPool *pool.FixedPool[CacheT]
}

type Cyw4343w[HostT sdio.Host, CacheT cache.CacheOps] struct {
	host   HostT
	events Dispatcher[AsyncEvent]

	requestIdCounter                  uint32
	backplaneWindowCurrentBaseAddress uint32
	chipId                            uint32
	txSeq                             uint8
	txMax                             uint8
	flowControl                       uint8
	busSleepEnabled                   bool
	busIsUp                           bool
	wlanUp                            bool
	clmLoaded                         bool
	apstaEnabled                      bool
	fwCapsLen                         uint16
	fwCapsBuf                         [maxCapsBufferSize]byte

	// Scratch buffer for frame headers; a field so it lives in DMA-capable
	// memory rather than on the stack.
	rxHeader [sdpcmHeaderLength]byte

	// Per-slot generation counters for idempotent, zero-allocation BufferHandle
	// and net.RxFrame release without heap closures.
	rxSlotGen [128]atomic.Uint32

	// Per-interface (bsscfg) receive callbacks.
	ifaces [maxInterface]struct {
		rxCallback func(frame net.RxFrame)
	}
	ap AccessPoint[HostT, CacheT]

	// Pending IOCTL response.
	ioctlWaitId    uint32
	ioctlResp      BufferHandle
	ioctlRespReady bool

	// Firmware event masks per bsscfg.
	eventMask     [maxInterface][eventMaskLength]byte
	eventMaskSent [maxInterface]bool

	// Link and interface state, guarded by stateMutex.
	joinStatus      [maxInterface]uint32
	joinAttemptDone bool
	staActive       bool
	linkUp          bool
	linkCallback    func(up bool)
	apUp            bool
	apWaiting       bool
	apSignal        bool
	clientCallback  func(mac [6]byte, joined bool)

	txPool      *pool.FixedPool[CacheT]
	rxPool      *pool.FixedPool[CacheT]
	controlPool *pool.FixedPool[CacheT]

	firmware []byte
	nvram    []byte
	clm      []byte

	debug bool

	hostWakeOOB bool

	// smallBuf stages short CMD53 transfers: Config.TransferBuffer or
	// smallTransferBuf. Access is serialized by transferMutex.
	smallBuf []byte

	mutex          sync.Mutex // Serializes bus polling and bring-up.
	iovarMutex     sync.Mutex // Serializes F2 transmissions (IOCTLs and data).
	ioctlRespMutex sync.Mutex
	eventMaskMutex sync.Mutex
	stateMutex     sync.Mutex
	scanMutex      sync.Mutex
	mcastMutex     sync.Mutex
}

// eventMaskLength is WL_EVENTING_MASK_LEN (events 0-127).
const eventMaskLength = 16

func New[Host sdio.Host, CacheT cache.CacheOps]() *Cyw4343w[Host, CacheT] {
	// Create an instance of the driver.
	c := &Cyw4343w[Host, CacheT]{
		requestIdCounter: 1,
		txSeq:            1,
	}
	c.ap.c = c

	return c
}

func (c *Cyw4343w[HostT, CacheT]) Configure(config Config[HostT, CacheT]) error {
	c.mutex.Lock()

	if len(config.Firmware) == 0 {
		c.mutex.Unlock()
		return errInvalidFirmwareImage
	}

	if len(config.Nvram) == 0 {
		c.mutex.Unlock()
		return errInvalidNvramImage
	}

	if len(config.Clm) == 0 {
		c.mutex.Unlock()
		return errInvalidClmImage
	}

	if config.TxPool == nil || config.RxPool == nil || config.ControlPool == nil {
		c.mutex.Unlock()
		return ErrBadArgument
	}

	c.host = config.Host
	c.firmware = config.Firmware
	c.nvram = config.Nvram
	c.clm = config.Clm
	c.debug = config.Debug
	c.hostWakeOOB = config.HostWakeOOB

	c.smallBuf = smallTransferBuf[:]
	if config.TransferBuffer != nil {
		if len(config.TransferBuffer) < blockSize || uintptr(unsafe.Pointer(&config.TransferBuffer[0]))%32 != 0 {
			c.mutex.Unlock()
			return hal.ErrInvalidBuffer
		}
		c.smallBuf = config.TransferBuffer[:blockSize]
	}

	c.txPool = config.TxPool
	c.rxPool = config.RxPool
	c.controlPool = config.ControlPool

	c.ap.c = c
	if c.requestIdCounter == 0 {
		c.requestIdCounter = 1
	}
	if c.txSeq == 0 {
		c.txSeq = 1
	}

	c.mutex.Unlock()
	return nil
}

func (c *Cyw4343w[HostT, CacheT]) Initialize() error {
	c.mutex.Lock()

	// Initialize the backplane.
	err := c.initBackplane()
	if err != nil {
		c.mutex.Unlock()
		return err
	}

	c.mutex.Unlock()
	return nil
}

func (c *Cyw4343w[HostT, CacheT]) InitializeCard() error {
	c.mutex.Lock()

	var resp sdio.Response
	var err error
	ready := false

	// Send CMD52 to reset the I/O portion of the card
	_, _ = c.host.SendCommand(sdio.Command{
		Class: sdio.CMD52,
		Argument: sdio.CMD52Args{
			Address:   0x06,
			Function:  0,
			ReadWrite: sdio.Write,
			Data:      0x08,
		}.Value(),
	})

	// Send CMD0 to reset the card
	_, err = c.host.SendCommand(sdio.Command{
		Class: sdio.CMD0,
	})

	if err != nil {
		c.mutex.Unlock()
		return err
	}

	// Send CMD5 with argument 0 to query the card
	_, err = c.host.SendCommand(sdio.Command{
		Class:    sdio.CMD5,
		Argument: 0,
	})

	if err != nil {
		c.mutex.Unlock()
		return err
	}

	for retry := 0; retry < 1000; retry++ {
		// Send CMD5 to get the ready status of the card.
		resp, err = c.host.SendCommand(sdio.Command{
			Class: sdio.CMD5,
			Argument: sdio.CMD5Args{
				VoltageBits: 0x00FF8000,
			}.Value(),
		})

		if err != nil {
			time.Sleep(time.Millisecond * 5)
			continue
		} else {
			r4 := sdio.R4(resp[0])
			if !r4.Ready() {
				// The card is not ready. Try again.
				time.Sleep(time.Millisecond * 5)
				continue
			}
			ready = true
		}
		break
	}

	if !ready {
		c.mutex.Unlock()
		return sdio.ErrNotReady
	}

	// Send CMD3 to get the address of the card.
	resp, err = c.host.SendCommand(sdio.Command{
		Class: sdio.CMD3,
	})

	if err != nil {
		c.mutex.Unlock()
		return err
	}

	r6 := sdio.R6(resp[0])

	// Send CMD7 with the returned RCA to select the card.
	_, err = c.host.SendCommand(sdio.Command{
		Class: sdio.CMD7,
		Argument: sdio.CMD7Args{
			RCA: r6.RCA(),
		}.Value(),
	})

	if err != nil {
		c.mutex.Unlock()
		return err
	}

	c.mutex.Unlock()
	return nil
}

func (c *Cyw4343w[HostT, CacheT]) initBackplane() error {
	// Enable the backplane.
	deadline := time.Now().Add(defaultTimeout)
	_ = deadline
	for {
		err := c.writeRegisterValue(busFunction, sdiodCccrIoen, 1, sdioFuncEnable1)
		if err != nil {
			return err
		}

		time.Sleep(time.Millisecond)

		var value uint32
		value, err = c.readRegisterValue(busFunction, sdiodCccrIoen, 1)
		if err != nil {
			return err
		}

		if value == sdioFuncEnable1 {
			break
		}

		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}
	}

	// Wait until the backplane is ready.
	deadline = time.Now().Add(defaultTimeout)
	for {
		err := c.writeRegisterValue(busFunction, sdiodCccrBlksize0, 1, 64)
		if err != nil {
			return err
		}

		time.Sleep(time.Millisecond)

		value, err := c.readRegisterValue(busFunction, sdiodCccrBlksize0, 1)
		if err != nil {
			return err
		}

		if value == 64 {
			break
		}

		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}
	}

	// Set all block register sizes.
	err := c.writeRegisterValue(busFunction, sdiodCccrBlksize0, 1, blockSize)
	if err != nil {
		return err
	}

	err = c.writeRegisterValue(busFunction, sdiodCccrF1blksize0, 1, blockSize)
	if err != nil {
		return err
	}

	err = c.writeRegisterValue(busFunction, sdiodCccrF2blksize0, 1, blockSize)
	if err != nil {
		return err
	}

	err = c.writeRegisterValue(busFunction, sdiodCccrF2blksize1, 1, 0)
	if err != nil {
		return err
	}

	// Enable interrupts.
	err = c.writeRegisterValue(busFunction, sdiodCccrInten, 1, 0x1|0x2|0x4)
	if err != nil {
		return err
	}

	// Wait for the backplane to be ready.
	deadline = time.Now().Add(defaultTimeout)
	for {
		value6, err := c.readRegisterValue(busFunction, sdiodCccrIordy, 1)
		if err != nil {
			return err
		}

		// Function 1 IO Ready.
		if value6&0x02 != 0 {
			break
		}

		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}

		time.Sleep(time.Millisecond)
	}

	// Set the ALP.
	err = c.writeRegisterValue(backplaneFunction, sdioChipClockCsr, 1, 0x08)
	if err != nil {
		return err
	}

	deadline = time.Now().Add(defaultTimeout)
	for {
		value3, err := c.readRegisterValue(backplaneFunction, sdioChipClockCsr, 1)
		if err != nil {
			return err
		}

		if value3&0x40 != 0 {
			break
		}

		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}
	}

	// Clear ALP request.
	err = c.writeRegisterValue(backplaneFunction, sdioChipClockCsr, 1, 0)
	if err != nil {
		return err
	}

	// Disable extra SDIO pull-ups.
	err = c.writeRegisterValue(backplaneFunction, sdioPullUp, 1, 0)
	if err != nil {
		return err
	}

	// Enable F1 and F2
	err = c.writeRegisterValue(busFunction, sdiodCccrIoen, 1, sdioFuncEnable1|sdioFuncEnable2)
	if err != nil {
		return err
	}

	// Route interrupts to WL_HOST_WAKE as well (active high), as WHD does in
	// whd_bus_sdio_init_oob_intr. The in-band SDIO interrupt still works.
	if c.hostWakeOOB {
		err = c.writeRegisterValue(busFunction, sdiodSepIntCtl, 1, sepIntrCtlMask|sepIntrCtlEn|sepIntrCtlPol)
		if err != nil {
			return err
		}
	}

	// Enable F2 interrupt only.
	err = c.writeRegisterValue(busFunction, sdiodCccrInten, 1, 0x01|0x04)
	if err != nil {
		return err
	}

	// Check if the chip supports CHIPID read from SDIO core and bootloader handshake.
	value7, err := c.readRegisterValue(busFunction, sdiodCccrBrcmCardcap, 1)
	if err != nil {
		return err
	}
	if value7&sdiodCccrBrcmCardcapChipidPresent != 0 {
		var addrLow, addrMid, addrHigh, devctl uint32
		var err error

		devctl, err = c.readRegisterValue(backplaneFunction, sbsdioDeviceCtl, 1)
		if err != nil {
			return err
		}

		err = c.writeRegisterValue(backplaneFunction, sbsdioDeviceCtl, 1, devctl|sbsdioDevctlAddrRst)
		if err != nil {
			return err
		}

		addrLow, err = c.readRegisterValue(backplaneFunction, sbsdioFunc1Sbaddrlow, 1)
		if err != nil {
			return err
		}

		addrMid, err = c.readRegisterValue(backplaneFunction, sbsdioFunc1Sbaddrmid, 1)
		if err != nil {
			return err
		}

		addrHigh, err = c.readRegisterValue(backplaneFunction, sbsdioFunc1Sbaddrhigh, 1)
		if err != nil {
			return err
		}

		regAddr := ((addrLow << 8) | (addrMid << 16) | (addrHigh << 24)) + sdioCoreChipidReg
		err = c.writeRegisterValue(backplaneFunction, sbsdioDeviceCtl, 1, devctl)
		if err != nil {
			return err
		}

		// Read the chip id.
		c.chipId, err = c.readBackplaneValue(regAddr, 2)
		if err != nil {
			return err
		}
	} else {
		c.chipId, err = c.readBackplaneValue(chipcommonBaseAddress, 2)
		if err != nil {
			return err
		}
	}

	err = c.downloadFirmware()
	if err != nil {
		return err
	}

	// Wait for F2 to be ready.
	deadline = time.Now().Add(defaultTimeout)
	for {
		value8, err := c.readRegisterValue(busFunction, sdiodCccrIordy, 1)
		if err != nil {
			return err
		}

		if value8&0x04 != 0 {
			break
		}

		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}
	}

	err = c.enableSaveRestore()
	if err != nil {
		return err
	}

	c.busSleepEnabled = true
	c.busIsUp = true

	// Poll for initial credits.
	err = c.poll()
	if err != nil {
		return err
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) LoadClm() error {
	if len(c.clm) == 0 {
		return errInvalidClmImage
	}

	const clmHeaderLength = 12
	// maxLoadLen is chosen so that the total iovar buffer (SDPCM + ioctl headers +
	// name + CLM header + payload) is exactly 512 bytes = 8 × 64-byte SDIO blocks.
	// Total = roundUp(ioctlCommandHeaderLength(28) + nameLen(8) + clmHeaderLength(12) + maxLoadLen, 4)
	//       = roundUp(48 + 464, 4) = 512
	const maxLoadLen = 464
	const chunkPayloadLen = clmHeaderLength + maxLoadLen

	offset := 0
	payload := c.clm
	clmLength := len(c.clm)
	for offset < clmLength {
		n := min(maxLoadLen, clmLength-offset)

		flags := uint16(1 << 12)
		if offset == 0 {
			flags |= 2 // first fragment
		}
		if offset+n == clmLength {
			flags |= 4 // last fragment
		}

		// Build directly inside a zeroed controlPool slot so no stack/heap
		// staging buffer is needed and the frame remains block-aligned for DMA.
		buf, req, err := c.beginIovar(staInterface, IovarStrClmload, true, chunkPayloadLen, 0)
		if err != nil {
			return err
		}
		binary.LittleEndian.PutUint16(buf[0:], flags)
		binary.LittleEndian.PutUint16(buf[2:], 2) // typ
		binary.LittleEndian.PutUint32(buf[4:], uint32(n))
		binary.LittleEndian.PutUint32(buf[8:], 0) // crc
		copy(buf[clmHeaderLength:clmHeaderLength+n], payload[:n])
		payload = payload[n:]

		if err = c.execControlClose(req); err != nil {
			return err
		}
		offset += n
	}

	c.clmLoaded = true
	return nil
}

func (c *Cyw4343w[HostT, CacheT]) downloadFirmware() error {
	ramStartAddress := atcmRamBaseAddress(c.chipId)
	if ramStartAddress != 0 {
		// For chips with ATCM RAM (e.g. CYW4373, CYW43909), halt and reset the ARM core.
		err := c.disableDeviceCore(wlanArmCore, wlanCoreFlagCpuHalt)
		if err != nil {
			return err
		}
		err = c.resetDeviceCore(wlanArmCore, wlanCoreFlagCpuHalt)
		if err != nil {
			return err
		}
	} else {
		err := c.disableDeviceCore(wlanArmCore, wlanCoreFlagNone)
		if err != nil {
			return err
		}

		err = c.disableDeviceCore(socramCore, wlanCoreFlagNone)
		if err != nil {
			return err
		}

		err = c.resetDeviceCore(socramCore, wlanCoreFlagNone)
		if err != nil {
			return err
		}

		err = c.chipSpecificSocsramInit()
		if err != nil {
			return err
		}
	}

	ramAddr := atcmRamBaseAddress(c.chipId)
	ramSize := chipRamSize(c.chipId)

	err := c.writeBackplaneBytes(ramAddr, c.firmware)
	if err != nil {
		return err
	}

	nvramLen := roundUp(uint32(len(c.nvram)), 4)
	err = c.writeBackplaneBytes(ramAddr+ramSize-4-nvramLen, c.nvram)
	if err != nil {
		return err
	}

	nvramLenWords := nvramLen / 4
	nvramLenMagic := ((^nvramLenWords) << 16) | nvramLenWords
	err = c.writeBackplaneValue(ramAddr+ramSize-4, 4, nvramLenMagic)
	if err != nil {
		return err
	}

	if ramStartAddress != 0 {
		// For ATCM chips, release the ARM core from halt by resetting without the CPU halt flag.
		err = c.resetDeviceCore(wlanArmCore, wlanCoreFlagNone)
		if err != nil {
			return err
		}
	} else {
		err = c.resetDeviceCore(wlanArmCore, wlanCoreFlagNone)
		if err != nil {
			return err
		}

		isUp, err := c.deviceCoreIsUp(wlanArmCore)
		if err != nil {
			return err
		}

		if !isUp {
			return errCoreIsNotUp
		}
	}

	// Wait until high throughput clock is ready.
	deadline := time.Now().Add(htTimeout)
	for {
		csr, err := c.readRegisterValue(backplaneFunction, sdioChipClockCsr, 1)
		if err != nil {
			return err
		}

		if csr&sbsdioHtAvail != 0 {
			break
		}

		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}

		time.Sleep(time.Millisecond)
	}

	// set up the interrupt mask and enable interrupts.
	base := sdiodCoreBaseAddress(c.chipId)
	err = c.writeBackplaneValue(base+0x24, 4, 0x000000F0)
	if err != nil {
		return err
	}

	err = c.writeBackplaneValue(base+0x34, 1, 0x01|0x02)
	if err != nil {
		return err
	}

	err = c.writeRegisterValue(backplaneFunction, sdioFunction2Watermark, 1, 8)
	if err != nil {
		return err
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) writeBackplaneValue(address uint32, length uint8, value uint32) error {
	err := c.setBackplaneWindow(address)
	if err != nil {
		return err
	}

	address &= sbOftAddrMask
	if length == 4 {
		address |= sbAccess24BFlag
	}

	_, err = c.transferValue(backplaneFunction, address, min(4, length), value, true)
	return err
}

func (c *Cyw4343w[HostT, CacheT]) readBackplaneValue(address uint32, length uint8) (uint32, error) {
	err := c.setBackplaneWindow(address)
	if err != nil {
		return 0, err
	}

	address &= sbOftAddrMask
	if length == 4 {
		address |= sbAccess24BFlag
	}

	raw, err := c.transferValue(backplaneFunction, address, min(4, length), 0, false)
	if err != nil {
		return 0, err
	}

	var mask uint32
	switch length {
	case 1:
		mask = 0x0000_00FF
	case 2:
		mask = 0x0000_FFFF
	case 3:
		mask = 0x00FF_FFFF
	default:
		mask = 0xFFFF_FFFF
	}

	return raw & mask, nil
}

func (c *Cyw4343w[HostT, CacheT]) writeBackplaneBytes(address uint32, data []byte) error {
	if err := c.busWake(); err != nil {
		return err
	}

	remaining := uint32(len(data))
	offset := uint32(0)
	for remaining > 0 {
		// Determine the transfer size for this chunk.
		transferSize := uint32(maxBackplaneTransferSize)
		if remaining < transferSize {
			transferSize = remaining
		}

		// Make sure we don't cross the backplane window boundary.
		windowOffset := address & backplaneAddressMask
		if windowOffset+transferSize >= backplaneWindowSize {
			transferSize = backplaneWindowSize - windowOffset
		}

		// Set backplane window.
		err := c.setBackplaneWindow(address)
		if err != nil {
			return err
		}

		// DataTransfer address within the window.
		transAddr := address & backplaneAddressMask
		chunk := data[offset : offset+transferSize]
		err = c.write(DataTransfer{
			Data:     chunk,
			Address:  transAddr,
			Function: uint32(backplaneFunction),
		})
		if err != nil {
			return err
		}

		address += transferSize
		offset += transferSize
		remaining -= transferSize
	}

	// Reset the backplane window address.
	err := c.setBackplaneWindow(0)
	if err != nil {
		return err
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) readBackplaneBytes(address uint32, data []byte) error {
	if err := c.busWake(); err != nil {
		return err
	}

	remaining := uint32(len(data))
	offset := uint32(0)
	for remaining > 0 {
		// Determine the transfer size for this chunk.
		transferSize := uint32(maxBackplaneTransferSize)
		if remaining < transferSize {
			transferSize = remaining
		}

		// Make sure we don't cross the backplane window boundary.
		windowOffset := address & backplaneAddressMask
		if windowOffset+transferSize >= backplaneWindowSize {
			transferSize = backplaneWindowSize - windowOffset
		}

		// Set backplane window.
		err := c.setBackplaneWindow(address)
		if err != nil {
			return err
		}

		// DataTransfer address within the window.
		transAddr := address & backplaneAddressMask
		err = c.read(DataTransfer{
			Data:     data[offset : offset+transferSize],
			Address:  transAddr,
			Function: uint32(backplaneFunction),
		})
		if err != nil {
			return err
		}

		address += transferSize
		offset += transferSize
		remaining -= transferSize
	}

	// Reset the backplane window address.
	err := c.setBackplaneWindow(0)
	if err != nil {
		return err
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) setBackplaneWindow(addr uint32) error {
	const upperMask32 = uint32(0xFF00_0000)
	const upperMiddleMask32 = uint32(0x00FF_0000)
	const lowerMiddleMask32 = uint32(0x0000_FF00)

	base := addr & ^uint32(backplaneAddressMask)
	if base == c.backplaneWindowCurrentBaseAddress {
		return nil
	}

	if (base & upperMask32) != (c.backplaneWindowCurrentBaseAddress & upperMask32) {
		// Write register value.
		err := c.writeRegisterValue(backplaneFunction, sdioBackplaneAddressHigh, 1, base>>24)
		if err != nil {
			return err
		}

		// Clear old value.
		c.backplaneWindowCurrentBaseAddress &= ^upperMask32

		// Set new value.
		c.backplaneWindowCurrentBaseAddress |= base & upperMask32
	}

	if (base & upperMiddleMask32) != (c.backplaneWindowCurrentBaseAddress & upperMiddleMask32) {
		// Write register value.
		err := c.writeRegisterValue(backplaneFunction, sdioBackplaneAddressMid, 1, base>>16)
		if err != nil {
			return err
		}

		// Clear old value.
		c.backplaneWindowCurrentBaseAddress &= ^upperMiddleMask32

		// Set new value.
		c.backplaneWindowCurrentBaseAddress |= base & upperMiddleMask32
	}

	if (base & lowerMiddleMask32) != (c.backplaneWindowCurrentBaseAddress & lowerMiddleMask32) {
		// Write register value.
		err := c.writeRegisterValue(backplaneFunction, sdioBackplaneAddressLow, 1, base>>8)
		if err != nil {
			return err
		}

		// Clear old value.
		c.backplaneWindowCurrentBaseAddress &= ^lowerMiddleMask32

		// Set new value.
		c.backplaneWindowCurrentBaseAddress |= base & lowerMiddleMask32
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) writeRegisterValue(function busFunctionType, address uint32, length uint8, value uint32) error {
	_, err := c.transferValue(function, address, min(4, length), value, true)
	return err
}

func (c *Cyw4343w[HostT, CacheT]) readRegisterValue(function busFunctionType, address uint32, length uint8) (uint32, error) {
	return c.transferValue(function, address, min(4, length), 0, false)
}

func (c *Cyw4343w[HostT, CacheT]) requestId() uint32 {
	return atomic.AddUint32(&c.requestIdCounter, 1)
}

func (c *Cyw4343w[HostT, CacheT]) chipSpecificSocsramInit() error {
	switch c.chipId {
	case 43430, 43439:
		const sramBase = 0x18000000 + 0x4000
		err := c.writeBackplaneValue(sramBase+0x10, 4, 0x3)
		if err != nil {
			return err
		}

		err = c.writeBackplaneValue(sramBase+0x44, 4, 0)
		if err != nil {
			return err
		}
	default:
		return nil
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) enableSaveRestore() error {
	ok, err := c.isFwSrCapable()
	if err != nil {
		return err
	}

	if ok {
		// Configure the WakeupCtrl register to set HtAvail request bit in chipClockCSR register after the sdiod core
		// is powered on.
		data, err := c.readRegisterValue(backplaneFunction, sdioWakeupCtrl, 1)
		if err != nil {
			return err
		}
		data |= sbsdioWctrlWlWakeTillHtAvail
		err = c.writeRegisterValue(backplaneFunction, sdioWakeupCtrl, 1, data)
		if err != nil {
			return err
		}
	}

	// Set brcmCardCapability to noCmdDecode mode. It makes sdiod_aos able to wake up the host for any activity of cmd
	// line, even though the module won't decode or respond.
	err = c.writeRegisterValue(busFunction, sdiodCccrBrcmCardcap, 1, sdiodCccrBrcmCardcapCmdNodec)
	if err != nil {
		return err
	}

	err = c.writeRegisterValue(backplaneFunction, sdioChipClockCsr, 1, sbsdioForceHt)
	if err != nil {
		return err
	}

	// Enable KeepSdioOn (KSO) bit for normal operation.
	data, err := c.readRegisterValue(backplaneFunction, sdioSleepCsr, 1)
	if err != nil {
		return err
	}

	if data&sbsdioSlpcsrKeepWlKso == 0 {
		data |= sbsdioSlpcsrKeepWlKso
		err = c.writeRegisterValue(backplaneFunction, sdioSleepCsr, 1, data)
		if err != nil {
			return err
		}
	}

	// Put SPI interface block to sleep.
	err = c.writeRegisterValue(backplaneFunction, sdioPullUp, 1, 0xF)
	if err != nil {
		return err
	}

	return nil
}

func (c *Cyw4343w[HostT, CacheT]) isFwSrCapable() (bool, error) {
	srCtrl, err := c.readBackplaneValue(chipcommonBaseAddress+0x508, 4)
	if err != nil {
		return false, err
	}
	return srCtrl != 0, nil
}

// busWake ensures the SDIO bus is awake and ready for backplane access.
// This must be called before any backplane register read/write when save/restore is enabled.
func (c *Cyw4343w[HostT, CacheT]) busWake() error {
	if !c.busSleepEnabled {
		return nil
	}

	// Set the KSO bit to wake the device.
	for attempt := 0; attempt < maxKsoAttempts; attempt++ {
		err := c.writeRegisterValue(backplaneFunction, sdioSleepCsr, 1, sbsdioSlpcsrKeepWlKso)
		if err != nil {
			time.Sleep(ksoWakeMs * time.Millisecond)
			continue
		}

		// Read back to verify KSO is set and device is on.
		val, err := c.readRegisterValue(backplaneFunction, sdioSleepCsr, 1)
		if err != nil {
			time.Sleep(ksoWaitMs * time.Millisecond)
			continue
		}

		if val&(sbsdioSlpcsrKeepWlKso|sbsdioSlpcsrWlDevon) == (sbsdioSlpcsrKeepWlKso | sbsdioSlpcsrWlDevon) {
			// Device is awake. Force HT clock.
			return c.writeRegisterValue(backplaneFunction, sdioChipClockCsr, 1, sbsdioForceHt)
		}

		time.Sleep(ksoWaitMs * time.Millisecond)
	}

	return errTimeout
}

// busSleep puts the SDIO bus into low-power mode when idle.
func (c *Cyw4343w[HostT, CacheT]) busSleep() error {
	if !c.busSleepEnabled {
		return nil
	}

	// Clear the ForceHT bit so the device can manage its own clocks.
	return c.writeRegisterValue(backplaneFunction, sdioChipClockCsr, 1, 0)
}

// ensureBackplaneUp verifies that WLAN function F2 is ready for data transfer.
func (c *Cyw4343w[HostT, CacheT]) ensureBackplaneUp() (bool, error) {
	if c.busIsUp {
		return true, nil
	}

	val, err := c.readRegisterValue(busFunction, sdiodCccrIordy, 1)
	if err != nil {
		return false, err
	}

	if val&sdioFuncEnable2 != 0 {
		c.busIsUp = true
		return true, nil
	}

	return false, nil
}
