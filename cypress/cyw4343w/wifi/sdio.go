package wifi

import (
	"encoding/binary"
	"sync"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/sdio"
)

// SDIOBusConfig configures an SDIOBus.
type SDIOBusConfig struct {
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
}

// SDIOBus reaches the chip over SDIO with CMD52 and CMD53.
type SDIOBus[HostT sdio.Host] struct {
	host        HostT
	hostWakeOOB bool

	// smallBuf stages short CMD53 transfers: TransferBuffer or
	// smallTransferBuf. Access is serialized by transferMutex.
	smallBuf []byte
}

// NewSDIOBus returns an SDIO transport over host.
func NewSDIOBus[HostT sdio.Host](host HostT, config SDIOBusConfig) (*SDIOBus[HostT], error) {
	b := &SDIOBus[HostT]{
		host:        host,
		hostWakeOOB: config.HostWakeOOB,
		smallBuf:    smallTransferBuf[:],
	}
	if config.TransferBuffer != nil {
		if len(config.TransferBuffer) < blockSize || uintptr(unsafe.Pointer(&config.TransferBuffer[0]))%32 != 0 {
			return nil, hal.ErrInvalidBuffer
		}
		b.smallBuf = config.TransferBuffer[:blockSize]
	}
	return b, nil
}

var transferMutex sync.Mutex

// smallTransferBuf stages 2..blockSize byte CMD53 transfers in static RAM
// (.bss) so SDIO DMA never touches caller stack/heap buffers (which may live
// in DTCM or D-cached SDRAM) and tail-block transfers avoid per-packet heap
// allocations. Access is serialized by transferMutex. It is the default
// SDIOBus.smallBuf; SDIOBusConfig.TransferBuffer replaces it where .bss is
// not DMA-reachable.
//
//sigo:align 32
var smallTransferBuf [blockSize]byte

// InitializeCard resets and enumerates the SDIO card (CMD0, CMD5, CMD3,
// CMD7). Call it before raising the bus width and clock and before
// Cyw4343w.Initialize.
func (b *SDIOBus[HostT]) InitializeCard() error {
	var resp sdio.Response
	var err error
	ready := false

	// Send CMD52 to reset the I/O portion of the card
	_, _ = b.host.SendCommand(sdio.Command{
		Class: sdio.CMD52,
		Argument: sdio.CMD52Args{
			Address:   0x06,
			Function:  0,
			ReadWrite: sdio.Write,
			Data:      0x08,
		}.Value(),
	})

	// Send CMD0 to reset the card
	if _, err = b.host.SendCommand(sdio.Command{Class: sdio.CMD0}); err != nil {
		return err
	}

	// Send CMD5 with argument 0 to query the card
	if _, err = b.host.SendCommand(sdio.Command{Class: sdio.CMD5}); err != nil {
		return err
	}

	for retry := 0; retry < 1000; retry++ {
		// Send CMD5 to get the ready status of the card.
		resp, err = b.host.SendCommand(sdio.Command{
			Class: sdio.CMD5,
			Argument: sdio.CMD5Args{
				VoltageBits: 0x00FF8000,
			}.Value(),
		})
		if err != nil || !sdio.R4(resp[0]).Ready() {
			time.Sleep(time.Millisecond * 5)
			continue
		}
		ready = true
		break
	}

	if !ready {
		return sdio.ErrNotReady
	}

	// Send CMD3 to get the address of the card.
	resp, err = b.host.SendCommand(sdio.Command{Class: sdio.CMD3})
	if err != nil {
		return err
	}

	// Send CMD7 with the returned RCA to select the card.
	_, err = b.host.SendCommand(sdio.Command{
		Class: sdio.CMD7,
		Argument: sdio.CMD7Args{
			RCA: sdio.R6(resp[0]).RCA(),
		}.Value(),
	})
	return err
}

func (b *SDIOBus[HostT]) init() error {
	// Enable the backplane.
	deadline := time.Now().Add(defaultTimeout)
	for {
		if err := b.writeValue(busFunction, sdiodCccrIoen, 1, sdioFuncEnable1); err != nil {
			return err
		}
		time.Sleep(time.Millisecond)
		value, err := b.readValue(busFunction, sdiodCccrIoen, 1)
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
		if err := b.writeValue(busFunction, sdiodCccrBlksize0, 1, 64); err != nil {
			return err
		}
		time.Sleep(time.Millisecond)
		value, err := b.readValue(busFunction, sdiodCccrBlksize0, 1)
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
	if err := b.writeValue(busFunction, sdiodCccrBlksize0, 1, blockSize); err != nil {
		return err
	}
	if err := b.writeValue(busFunction, sdiodCccrF1blksize0, 1, blockSize); err != nil {
		return err
	}
	if err := b.writeValue(busFunction, sdiodCccrF2blksize0, 1, blockSize); err != nil {
		return err
	}
	if err := b.writeValue(busFunction, sdiodCccrF2blksize1, 1, 0); err != nil {
		return err
	}

	// Enable interrupts.
	if err := b.writeValue(busFunction, sdiodCccrInten, 1, 0x1|0x2|0x4); err != nil {
		return err
	}

	// Wait for the backplane to be ready.
	deadline = time.Now().Add(defaultTimeout)
	for {
		value, err := b.readValue(busFunction, sdiodCccrIordy, 1)
		if err != nil {
			return err
		}
		// Function 1 IO Ready.
		if value&0x02 != 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return sdio.ErrTimeout
		}
		time.Sleep(time.Millisecond)
	}
}

func (b *SDIOBus[HostT]) enableWLAN() error {
	// Disable extra SDIO pull-ups.
	if err := b.writeValue(backplaneFunction, sdioPullUp, 1, 0); err != nil {
		return err
	}

	// Enable F1 and F2
	if err := b.writeValue(busFunction, sdiodCccrIoen, 1, sdioFuncEnable1|sdioFuncEnable2); err != nil {
		return err
	}

	// Route interrupts to WL_HOST_WAKE as well (active high), as WHD does in
	// whd_bus_sdio_init_oob_intr. The in-band SDIO interrupt still works.
	if b.hostWakeOOB {
		if err := b.writeValue(busFunction, sdiodSepIntCtl, 1, sepIntrCtlMask|sepIntrCtlEn|sepIntrCtlPol); err != nil {
			return err
		}
	}

	// Enable F2 interrupt only.
	return b.writeValue(busFunction, sdiodCccrInten, 1, 0x01|0x04)
}

func (b *SDIOBus[HostT]) chipIDAddress() (uint32, error) {
	// Check if the chip supports CHIPID read from SDIO core and bootloader handshake.
	cardcap, err := b.readValue(busFunction, sdiodCccrBrcmCardcap, 1)
	if err != nil {
		return 0, err
	}
	if cardcap&sdiodCccrBrcmCardcapChipidPresent == 0 {
		return chipcommonBaseAddress, nil
	}

	devctl, err := b.readValue(backplaneFunction, sbsdioDeviceCtl, 1)
	if err != nil {
		return 0, err
	}
	if err = b.writeValue(backplaneFunction, sbsdioDeviceCtl, 1, devctl|sbsdioDevctlAddrRst); err != nil {
		return 0, err
	}
	addrLow, err := b.readValue(backplaneFunction, sbsdioFunc1Sbaddrlow, 1)
	if err != nil {
		return 0, err
	}
	addrMid, err := b.readValue(backplaneFunction, sbsdioFunc1Sbaddrmid, 1)
	if err != nil {
		return 0, err
	}
	addrHigh, err := b.readValue(backplaneFunction, sbsdioFunc1Sbaddrhigh, 1)
	if err != nil {
		return 0, err
	}
	if err = b.writeValue(backplaneFunction, sbsdioDeviceCtl, 1, devctl); err != nil {
		return 0, err
	}
	return ((addrLow << 8) | (addrMid << 16) | (addrHigh << 24)) + sdioCoreChipidReg, nil
}

func (b *SDIOBus[HostT]) wlanReady() (bool, error) {
	value, err := b.readValue(busFunction, sdiodCccrIordy, 1)
	if err != nil {
		return false, err
	}
	return value&sdioFuncEnable2 != 0, nil
}

func (b *SDIOBus[HostT]) pendingInterrupts() (bool, error) { return false, nil }

func (b *SDIOBus[HostT]) frameLength() (uint32, bool, error) { return 0, false, nil }

// abortRead sends an I/O abort to terminate a failed SDIO transfer on F2.
func (b *SDIOBus[HostT]) abortRead() {
	// Write to the CCCR I/O Abort register to abort the current F2 operation.
	_ = b.writeValue(busFunction, sdiodCccrIoabort, 1, uint32(wlanFunction))

	// Also set the read frame terminate bit in the frame control register.
	_ = b.writeValue(backplaneFunction, sdioFrameControl, 1, sfcRfTerm)
}

func (b *SDIOBus[HostT]) saveRestore() error {
	// Set brcmCardCapability to noCmdDecode mode. It makes sdiod_aos able to
	// wake up the host for any activity of cmd line, even though the module
	// won't decode or respond.
	return b.writeValue(busFunction, sdiodCccrBrcmCardcap, 1, sdiodCccrBrcmCardcapCmdNodec)
}

func (b *SDIOBus[HostT]) sleepPullUps() bool { return true }

func (b *SDIOBus[HostT]) writeValue(function busFunctionType, address uint32, length uint8, value uint32) error {
	_, err := b.transferValue(function, address, min(4, length), value, true)
	return err
}

func (b *SDIOBus[HostT]) readValue(function busFunctionType, address uint32, length uint8) (uint32, error) {
	return b.transferValue(function, address, min(4, length), 0, false)
}

func (b *SDIOBus[HostT]) writeBytes(function busFunctionType, address uint32, data []byte) error {
	return b.transfer(function, address, data, true)
}

func (b *SDIOBus[HostT]) readBytes(function busFunctionType, address uint32, data []byte) error {
	return b.transfer(function, address, data, false)
}

// transferValue reads or writes a 1..4 byte register or backplane value without
// constructing a caller slice, avoiding heap escape of 4-byte scratch arrays on
// hot polling and bus-wake paths.
func (b *SDIOBus[HostT]) transferValue(function busFunctionType, address uint32, length uint8, value uint32, write bool) (uint32, error) {
	direction := sdio.Read
	if write {
		direction = sdio.Write
	}

	transferMutex.Lock()

	if length == 1 {
		args := sdio.CMD52Args{
			Address:   address,
			Raw:       sdio.Normal,
			Function:  uint32(function),
			ReadWrite: direction,
		}
		if write {
			args.Data = value & 0xFF
		}

		resp, err := b.host.SendCommand(sdio.Command{
			Class:    sdio.CMD52,
			Argument: args.Value(),
		})
		if err != nil {
			transferMutex.Unlock()
			return 0, err
		}

		r5 := sdio.R5(resp[0])
		if r5.Flags()&sdio.R5ErrorBits != 0 {
			transferMutex.Unlock()
			return 0, sdio.ErrCommandFail
		}

		var out uint32
		if !write {
			out = uint32(r5.Data())
		}
		transferMutex.Unlock()
		return out, nil
	}

	buf := b.smallBuf[:length]
	if write {
		binary.LittleEndian.PutUint32(b.smallBuf[:4], value)
	} else {
		binary.LittleEndian.PutUint32(b.smallBuf[:4], 0)
	}

	resp, err := b.host.SendCommand(sdio.Command{
		Data:  buf,
		Class: sdio.CMD53,
		Argument: sdio.CMD53Args{
			Count:     uint32(length),
			Address:   address,
			OpCode:    sdio.Incrementing,
			BlockMode: sdio.Bytes,
			Function:  uint32(function),
			ReadWrite: direction,
		}.Value(),
	})
	if err != nil {
		transferMutex.Unlock()
		return 0, err
	}

	r5 := sdio.R5(resp[0])
	if r5.Flags()&sdio.R5ErrorBits != 0 {
		transferMutex.Unlock()
		return 0, sdio.ErrCommandFail
	}

	var out uint32
	if !write {
		out = binary.LittleEndian.Uint32(b.smallBuf[:4])
	}
	transferMutex.Unlock()
	return out, nil
}

func (b *SDIOBus[HostT]) transfer(function busFunctionType, address uint32, data []byte, write bool) error {
	var resp sdio.Response
	var err error

	direction := sdio.Read
	if write {
		direction = sdio.Write
	}

	// Only one goroutine should be using the SDIO interface at a time.
	transferMutex.Lock()

	// Send the packet.
	if len(data) == 1 {
		args := sdio.CMD52Args{
			Address:   address,
			Raw:       sdio.Normal,
			Function:  uint32(function),
			ReadWrite: direction,
		}

		if write {
			args.Data = uint32(data[0])
		}

		// Write a single byte using CMD52.
		resp, err = b.host.SendCommand(sdio.Command{
			Data:     data,
			Class:    sdio.CMD52,
			Argument: args.Value(),
		})

		if err != nil {
			transferMutex.Unlock()
			return err
		}

		// Check the response for an error.
		r5 := sdio.R5(resp[0])
		if r5.Flags()&sdio.R5ErrorBits != 0 {
			transferMutex.Unlock()
			return sdio.ErrCommandFail
		}

		if !write {
			// Copy the data into the buffer.
			data[0] = r5.Data()
		}

		transferMutex.Unlock()
		return nil
	} else if len(data) >= 64 {
		// Write using CMD53 in block mode.
		err := b.transferBlocks(function, address, data, write)
		transferMutex.Unlock()
		return err
	}

	// Transfer 2-63 bytes using CMD53 in byte mode via the static staging buffer.
	buf := b.smallBuf[:len(data)]
	if write {
		copy(buf, data)
	}
	resp, err = b.host.SendCommand(sdio.Command{
		Data:  buf,
		Class: sdio.CMD53,
		Argument: sdio.CMD53Args{
			Count:     uint32(len(data)),
			Address:   address,
			OpCode:    sdio.Incrementing,
			BlockMode: sdio.Bytes,
			Function:  uint32(function),
			ReadWrite: direction,
		}.Value(),
	})

	if err != nil {
		transferMutex.Unlock()
		return err
	}

	// Check the response for an error.
	r5 := sdio.R5(resp[0])
	if r5.Flags()&sdio.R5ErrorBits != 0 {
		transferMutex.Unlock()
		return sdio.ErrCommandFail
	}

	if !write {
		copy(data, buf)
	}

	transferMutex.Unlock()
	return nil
}

func (b *SDIOBus[HostT]) transferBlocks(function busFunctionType, address uint32, data []byte, write bool) error {
	var resp sdio.Response
	var err error
	cmd := sdio.Command{
		Class:     sdio.CMD53,
		BlockSize: blockSize,
	}

	args := sdio.CMD53Args{
		Count:     uint32(max(len(data)/blockSize, 1)),
		Address:   address,
		OpCode:    sdio.Incrementing,
		BlockMode: sdio.Blocks,
		Function:  uint32(function),
		ReadWrite: sdio.Read,
	}

	if write {
		args.ReadWrite = sdio.Write
	}

	remaining := len(data) % blockSize
	fullBlockBytes := len(data) - remaining
	if fullBlockBytes > 0 {
		cmd.Data = data[:fullBlockBytes]
		cmd.Argument = args.Value()
		resp, err = b.host.SendCommand(cmd)
		if err != nil {
			return err
		}

		// Check the response for an error.
		r5 := sdio.R5(resp[0])
		if r5.Flags()&sdio.R5ErrorBits != 0 {
			return sdio.ErrCommandFail
		}
	}

	if remaining > 0 {
		// Stage the remaining bytes in the static DMA-safe block buffer.
		buf := b.smallBuf
		if write {
			copy(buf, data[fullBlockBytes:])
			clear(buf[remaining:])
		}

		// Set up the command args for the final transfer.
		cmd.Data = buf
		args.Count = 1
		if args.OpCode == sdio.Incrementing {
			args.Address += uint32(fullBlockBytes)
		}

		// Send the remaining block.
		cmd.Argument = args.Value()
		resp, err = b.host.SendCommand(cmd)
		if err != nil {
			return err
		}

		// Check the response for an error.
		r5 := sdio.R5(resp[0])
		if r5.Flags()&sdio.R5ErrorBits != 0 {
			return sdio.ErrCommandFail
		}

		if !write {
			copy(data[fullBlockBytes:], buf[:remaining])
		}
	}

	return nil
}
