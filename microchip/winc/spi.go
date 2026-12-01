package winc

import "time"

const (
	cmdDMAWrite       byte = 0xC1
	cmdDMARead        byte = 0xC2
	cmdInternalWrite  byte = 0xC3
	cmdInternalRead   byte = 0xC4
	cmdTerminate      byte = 0xC5
	cmdRepeatData     byte = 0xC6
	cmdDMAExtWrite    byte = 0xC7
	cmdDMAExtRead     byte = 0xC8
	cmdDMASingleWrite byte = 0xC9
	cmdDMASingleRead  byte = 0xCA
	cmdSoftReset      byte = 0xCF

	spiRespRetryCount = 10
	spiBusRetryCount  = 10

	dataSeqFirst  byte = 0xF1
	dataSeqMiddle byte = 0xF2
	dataSeqLast   byte = 0xF3
)

func (d *Device[SPIT, PinT, CacheT]) spiWrite(b []byte) error {
	d.spi.Select()
	n, err := d.spi.Write(b)
	d.spi.Deselect()
	if err != nil {
		return err
	}
	if n != len(b) {
		return ErrBusFail
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) spiRead(b []byte) error {
	d.spi.Select()
	n, err := d.spi.Read(b)
	d.spi.Deselect()
	if err != nil {
		return err
	}
	if n != len(b) {
		return ErrBusFail
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) spiInit() error {
	if d.packetSize == 0 {
		d.packetSize = defaultPacketSize
	}
	d.crcEnabled = true

	reg, err := d.readRegister(regSPIProto)
	if err != nil {
		// Retry with CRC disabled in case the chip was warm-restarted after CRC was turned off.
		d.crcEnabled = false
		reg, err = d.readRegister(regSPIProto)
		if err != nil {
			return ErrProtocolFailed
		}
	}

	if d.crcEnabled {
		// Clear CRC enable bits (bits 2..3) and packet size field (bits 4..6).
		reg &^= 0x0C
		reg &^= 0x70
		reg |= 0x5 << 4
		if err = d.writeRegister(regSPIProto, reg); err != nil {
			return err
		}
		d.crcEnabled = false
	}

	// Verify that we can read the chip ID cleanly with CRC disabled.
	if _, err = d.readRegister(regChipID); err != nil {
		return err
	}

	// Configure the SPI burst packet size.
	reg, err = d.readRegister(regSPIProto)
	if err != nil {
		return err
	}
	reg &^= 0x7 << 4
	switch d.packetSize {
	case 256:
		reg |= 0 << 4
	case 512:
		reg |= 1 << 4
	case 1024:
		reg |= 2 << 4
	case 2048:
		reg |= 3 << 4
	case 4096:
		reg |= 4 << 4
	case 8192:
		reg |= 5 << 4
	default:
		return ErrInvalidPacketSize
	}
	return d.writeRegister(regSPIProto, reg)
}

func (d *Device[SPIT, PinT, CacheT]) spiSendCmd(cmd byte, addr, val, sz uint32, clockless bool) error {
	bc := d.spiCmdBuf[:]
	var cmdLen int

	bc[0] = cmd
	switch cmd {
	case cmdDMASingleRead:
		bc[1] = byte(addr >> 16)
		bc[2] = byte(addr >> 8)
		bc[3] = byte(addr)
		cmdLen = 4
	case cmdInternalRead:
		bc[1] = byte(addr >> 8)
		if clockless {
			bc[1] |= 1 << 7
		}
		bc[2] = byte(addr)
		bc[3] = 0x00
		cmdLen = 4
	case cmdSoftReset:
		bc[1] = 0xFF
		bc[2] = 0xFF
		bc[3] = 0xFF
		cmdLen = 4
	case cmdTerminate, cmdRepeatData:
		bc[1] = 0x00
		bc[2] = 0x00
		bc[3] = 0x00
		cmdLen = 4
	case cmdDMAExtWrite, cmdDMAExtRead:
		bc[1] = byte(addr >> 16)
		bc[2] = byte(addr >> 8)
		bc[3] = byte(addr)
		bc[4] = byte(sz >> 16)
		bc[5] = byte(sz >> 8)
		bc[6] = byte(sz)
		cmdLen = 7
	case cmdInternalWrite:
		bc[1] = byte(addr >> 8)
		if clockless {
			bc[1] |= 1 << 7
		}
		bc[2] = byte(addr)
		bc[3] = byte(val >> 24)
		bc[4] = byte(val >> 16)
		bc[5] = byte(val >> 8)
		bc[6] = byte(val)
		cmdLen = 7
	case cmdDMASingleWrite:
		bc[1] = byte(addr >> 16)
		bc[2] = byte(addr >> 8)
		bc[3] = byte(addr)
		bc[4] = byte(val >> 24)
		bc[5] = byte(val >> 16)
		bc[6] = byte(val >> 8)
		bc[7] = byte(val)
		cmdLen = 8
	default:
		return ErrBusFail
	}

	if d.crcEnabled {
		bc[cmdLen] = crc7(bc[:cmdLen]) << 1
		cmdLen++
	}
	return d.spiWrite(bc[:cmdLen])
}

func (d *Device[SPIT, PinT, CacheT]) spiCmdResp(cmd byte, clockless bool) error {
	one := d.spiRspBuf[:1]

	if cmd == cmdSoftReset || cmd == cmdTerminate || cmd == cmdRepeatData {
		if err := d.spiRead(one); err != nil {
			return err
		}
	}

	matched := false
	for retry := 0; retry <= spiRespRetryCount; retry++ {
		if err := d.spiRead(one); err != nil {
			return err
		}
		if one[0] == cmd || clockless {
			if one[0] == cmd {
				matched = true
			}
			break
		}
	}
	if !matched {
		return ErrBusFail
	}

	for retry := 0; retry <= spiRespRetryCount; retry++ {
		if err := d.spiRead(one); err != nil {
			return err
		}
		if one[0] == 0x00 {
			return nil
		}
		if clockless {
			return busErrorState(one[0] & 0x0F).err()
		}
	}
	return busErrorState(one[0] & 0x0F).err()
}

func (d *Device[SPIT, PinT, CacheT]) spiDataRead(dst []byte, clockless bool) error {
	pktSz := int(d.packetSize)
	if pktSz <= 0 {
		pktSz = defaultPacketSize
	}
	one := d.spiRspBuf[:1]
	crcBuf := d.spiTwoBuf[:]

	offset := 0
	for offset < len(dst) {
		nbytes := len(dst) - offset
		if nbytes > pktSz {
			nbytes = pktSz
		}

		gotStart := false
		for retry := 0; retry <= spiRespRetryCount; retry++ {
			if err := d.spiRead(one); err != nil {
				return err
			}
			if one[0]&0xF0 == 0xF0 {
				gotStart = true
				break
			}
		}
		if !gotStart && !clockless {
			return ErrNoStartHeader
		}

		if err := d.spiRead(dst[offset : offset+nbytes]); err != nil {
			return err
		}

		if !clockless && d.crcEnabled {
			if err := d.spiRead(crcBuf); err != nil {
				return err
			}
		}

		offset += nbytes
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) spiDataWrite(src []byte) error {
	pktSz := int(d.packetSize)
	if pktSz <= 0 {
		pktSz = defaultPacketSize
	}
	one := d.spiRspBuf[:1]
	crcBuf := d.spiTwoBuf[:]
	crcBuf[0] = 0
	crcBuf[1] = 0

	offset := 0
	remaining := len(src)
	for remaining > 0 {
		nbytes := remaining
		if nbytes > pktSz {
			nbytes = pktSz
		}

		if offset == 0 {
			if remaining <= pktSz {
				one[0] = dataSeqLast
			} else {
				one[0] = dataSeqFirst
			}
		} else if remaining <= pktSz {
			one[0] = dataSeqLast
		} else {
			one[0] = dataSeqMiddle
		}

		if err := d.spiWrite(one); err != nil {
			return err
		}
		if err := d.spiWrite(src[offset : offset+nbytes]); err != nil {
			return err
		}
		if d.crcEnabled {
			if err := d.spiWrite(crcBuf); err != nil {
				return err
			}
		}

		offset += nbytes
		remaining -= nbytes
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) spiDataWriteResp() error {
	rspLen := 3
	if d.crcEnabled {
		rspLen = 2
	}
	rsp := d.spiRspBuf[:rspLen]
	if err := d.spiRead(rsp); err != nil {
		return err
	}
	if errCode := rsp[rspLen-1]; errCode != 0 {
		return busErrorState(errCode & 0x0F).err()
	}
	if rsp[rspLen-2] != 0xC3 {
		return ErrBusFail
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) spiSoftResetLocked() {
	time.Sleep(time.Millisecond)
	_ = d.spiSendCmd(cmdSoftReset, 0, 0, 0, false)
	_ = d.spiCmdResp(cmdSoftReset, false)
	time.Sleep(time.Millisecond)
}

func (d *Device[SPIT, PinT, CacheT]) readRegister(address uint32) (uint32, error) {
	d.spiMutex.Lock()
	var lastErr error
	for retry := 0; retry < spiBusRetryCount; retry++ {
		cmd := cmdDMASingleRead
		clockless := false
		if address <= 0xFF {
			cmd = cmdInternalRead
			clockless = true
		}

		if err := d.spiSendCmd(cmd, address, 0, 4, clockless); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if err := d.spiCmdResp(cmd, clockless); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		buf := d.spiRspBuf[:4]
		if err := d.spiDataRead(buf, clockless); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}

		val := uint32(buf[0]) |
			uint32(buf[1])<<8 |
			uint32(buf[2])<<16 |
			uint32(buf[3])<<24
		d.spiMutex.Unlock()
		return val, nil
	}
	d.spiMutex.Unlock()
	return 0, lastErr
}

func (d *Device[SPIT, PinT, CacheT]) writeRegister(address, value uint32) error {
	d.spiMutex.Lock()
	var lastErr error
	for retry := 0; retry < spiBusRetryCount; retry++ {
		cmd := cmdDMASingleWrite
		clockless := false
		if address <= 0x30 {
			cmd = cmdInternalWrite
			clockless = true
		}

		if err := d.spiSendCmd(cmd, address, value, 4, clockless); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if address == regGlbReset0 {
			d.spiMutex.Unlock()
			return nil
		}
		if err := d.spiCmdResp(cmd, clockless); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		d.spiMutex.Unlock()
		return nil
	}
	d.spiMutex.Unlock()
	return lastErr
}

func (d *Device[SPIT, PinT, CacheT]) readBlock(address uint32, dst []byte) error {
	if len(dst) == 0 {
		return nil
	}
	d.spiMutex.Lock()
	offset := 0
	for offset < len(dst) {
		chunk := dst[offset:]
		if len(chunk) > spiBusMaxBlock {
			chunk = chunk[:spiBusMaxBlock]
		}
		if err := d.readBlockChunkLocked(address+uint32(offset), chunk); err != nil {
			d.spiMutex.Unlock()
			return err
		}
		offset += len(chunk)
	}
	d.spiMutex.Unlock()
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) readBlockChunkLocked(address uint32, dst []byte) error {
	target := dst
	singleByte := len(dst) == 1
	if singleByte {
		// Workaround WINC SPI DMA hardware limitation on 1-byte block reads.
		d.spiTwoBuf[0] = 0
		d.spiTwoBuf[1] = 0
		target = d.spiTwoBuf[:]
	}

	var lastErr error
	for retry := 0; retry < spiBusRetryCount; retry++ {
		if err := d.spiSendCmd(cmdDMAExtRead, address, 0, uint32(len(target)), false); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if err := d.spiCmdResp(cmdDMAExtRead, false); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if err := d.spiDataRead(target, false); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if singleByte {
			dst[0] = d.spiTwoBuf[0]
		}
		return nil
	}
	return lastErr
}

func (d *Device[SPIT, PinT, CacheT]) writeBlock(address uint32, src []byte) error {
	if len(src) == 0 {
		return nil
	}
	d.spiMutex.Lock()
	offset := 0
	for offset < len(src) {
		chunk := src[offset:]
		if len(chunk) > spiBusMaxBlock {
			chunk = chunk[:spiBusMaxBlock]
		}
		if err := d.writeBlockChunkLocked(address+uint32(offset), chunk); err != nil {
			d.spiMutex.Unlock()
			return err
		}
		offset += len(chunk)
	}
	d.spiMutex.Unlock()
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) writeBlockChunkLocked(address uint32, src []byte) error {
	payload := src
	if len(src) == 1 {
		// Workaround WINC SPI DMA hardware limitation on 1-byte block writes.
		d.spiTwoBuf[0] = src[0]
		d.spiTwoBuf[1] = 0
		payload = d.spiTwoBuf[:]
	}

	var lastErr error
	for retry := 0; retry < spiBusRetryCount; retry++ {
		if err := d.spiSendCmd(cmdDMAExtWrite, address, 0, uint32(len(payload)), false); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if err := d.spiCmdResp(cmdDMAExtWrite, false); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if err := d.spiDataWrite(payload); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		if err := d.spiDataWriteResp(); err != nil {
			lastErr = err
			d.spiSoftResetLocked()
			continue
		}
		return nil
	}
	return lastErr
}
