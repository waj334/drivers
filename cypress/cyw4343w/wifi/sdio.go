package wifi

import (
	"encoding/binary"
	"sync"

	"pkg.si-go.dev/chip/core/hal/sdio"
)

type DataTransfer struct {
	Data     []byte
	Address  uint32
	Function uint32
}

var transferMutex sync.Mutex

// smallTransferBuf stages 2..blockSize byte CMD53 transfers in static RAM
// (.bss) so SDIO DMA never touches caller stack/heap buffers (which may live
// in DTCM or D-cached SDRAM) and tail-block transfers avoid per-packet heap
// allocations. Access is serialized by transferMutex. It is the default
// Cyw4343w.smallBuf; Config.TransferBuffer replaces it where .bss is not
// DMA-reachable.
//
//sigo:align 32
var smallTransferBuf [blockSize]byte

func (c *Cyw4343w[HostT, CacheT]) write(transfer DataTransfer) error {
	return c.transfer(transfer, true)
}

func (c *Cyw4343w[HostT, CacheT]) read(transfer DataTransfer) error {
	return c.transfer(transfer, false)
}

// transferValue reads or writes a 1..4 byte register or backplane value without
// constructing a caller slice, avoiding heap escape of 4-byte scratch arrays on
// hot polling and bus-wake paths.
func (c *Cyw4343w[HostT, CacheT]) transferValue(function busFunctionType, address uint32, length uint8, value uint32, write bool) (uint32, error) {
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

		resp, err := c.host.SendCommand(sdio.Command{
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

	buf := c.smallBuf[:length]
	if write {
		binary.LittleEndian.PutUint32(c.smallBuf[:4], value)
	} else {
		binary.LittleEndian.PutUint32(c.smallBuf[:4], 0)
	}

	resp, err := c.host.SendCommand(sdio.Command{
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
		out = binary.LittleEndian.Uint32(c.smallBuf[:4])
	}
	transferMutex.Unlock()
	return out, nil
}

func (c *Cyw4343w[HostT, CacheT]) transfer(transfer DataTransfer, write bool) error {
	var resp sdio.Response
	var err error

	direction := sdio.Read
	if write {
		direction = sdio.Write
	}

	// Only one goroutine should be using the SDIO interface at a time.
	transferMutex.Lock()

	// Send the packet.
	if len(transfer.Data) == 1 {
		args := sdio.CMD52Args{
			Address:   transfer.Address,
			Raw:       sdio.Normal,
			Function:  transfer.Function,
			ReadWrite: direction,
		}

		if write {
			args.Data = uint32(transfer.Data[0])
		}

		// Write a single byte using CMD52.
		resp, err = c.host.SendCommand(sdio.Command{
			Data:     transfer.Data,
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
			transfer.Data[0] = r5.Data()
		}

		transferMutex.Unlock()
		return nil
	} else if len(transfer.Data) >= 64 {
		// Write using CMD53 in block mode.
		err := c.transferBlocks(transfer, write)
		transferMutex.Unlock()
		return err
	}

	// Transfer 2-63 bytes using CMD53 in byte mode via the static staging buffer.
	buf := c.smallBuf[:len(transfer.Data)]
	if write {
		copy(buf, transfer.Data)
	}
	resp, err = c.host.SendCommand(sdio.Command{
		Data:  buf,
		Class: sdio.CMD53,
		Argument: sdio.CMD53Args{
			Count:     uint32(len(transfer.Data)),
			Address:   transfer.Address,
			OpCode:    sdio.Incrementing,
			BlockMode: sdio.Bytes,
			Function:  transfer.Function,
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
		copy(transfer.Data, buf)
	}

	transferMutex.Unlock()
	return nil
}

func (c *Cyw4343w[HostT, CacheT]) transferBlocks(transfer DataTransfer, write bool) error {
	var resp sdio.Response
	var err error
	cmd := sdio.Command{
		Class:     sdio.CMD53,
		BlockSize: blockSize,
	}

	args := sdio.CMD53Args{
		Count:     uint32(max(len(transfer.Data)/blockSize, 1)),
		Address:   transfer.Address,
		OpCode:    sdio.Incrementing,
		BlockMode: sdio.Blocks,
		Function:  transfer.Function,
		ReadWrite: sdio.Read,
	}

	if write {
		args.ReadWrite = sdio.Write
	}

	remaining := len(transfer.Data) % blockSize
	fullBlockBytes := len(transfer.Data) - remaining
	if fullBlockBytes > 0 {
		cmd.Data = transfer.Data[:fullBlockBytes]
		cmd.Argument = args.Value()
		resp, err = c.host.SendCommand(cmd)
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
		b := c.smallBuf
		if write {
			copy(b, transfer.Data[fullBlockBytes:])
			clear(b[remaining:])
		}

		// Set up the command args for the final transfer.
		cmd.Data = b
		args.Count = 1
		if args.OpCode == sdio.Incrementing {
			args.Address += uint32(fullBlockBytes)
		}

		// Send the remaining block.
		cmd.Argument = args.Value()
		resp, err = c.host.SendCommand(cmd)
		if err != nil {
			return err
		}

		// Check the response for an error.
		r5 := sdio.R5(resp[0])
		if r5.Flags()&sdio.R5ErrorBits != 0 {
			return sdio.ErrCommandFail
		}

		if !write {
			copy(transfer.Data[fullBlockBytes:], b[:remaining])
		}
	}

	return nil
}
