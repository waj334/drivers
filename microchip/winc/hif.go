package winc

import (
	"encoding/binary"
	"net/device"
	"time"
)

const (
	bootromTimeout       = 4 * time.Second
	firmwareStartTimeout = 4 * time.Second
	maxFramesPerPoll     = 32
)

func (d *Device[SPIT, PinT, CacheT]) hifInitLocked() error {
	d.sleepMode = PowerSaveDisabled
	d.chipSleepCnt = 0
	d.rxDone = 0
	d.rxAddr = 0
	d.rxSize = 0

	if err := d.spiInit(); err != nil {
		return err
	}

	chipID, err := d.readChipIDLocked()
	if err != nil {
		return err
	}
	// Accept ATWINC1500 (0x15xxxx) and ATWINC3400 (0x30xxxx).
	if (chipID&0xFFFFF000) != 0x150000 && (chipID&0xFFF00000) != 0x300000 {
		return ErrIncompatibleChip
	}

	if err = d.waitForBootromLocked(); err != nil {
		return err
	}

	if err = d.waitForFirmwareStartLocked(); err != nil {
		return err
	}

	if err = d.enableChipInterruptsLocked(); err != nil {
		return err
	}

	_ = d.readFirmwareInfoLocked()
	if mac, merr := d.readMACAddressLocked(); merr == nil {
		d.mac = mac
		d.macValid = true
	}

	return nil
}

// InitDownload places the WINC SoC into firmware/certificate download mode
// (CPU halted, ROM UART interrupts disabled) for use with SerialBridge.
func (d *Device[SPIT, PinT, CacheT]) InitDownload() error {
	d.pollMutex.Lock()
	if !d.disableIRQ {
		d.irq.SetInterrupt(irqMode, nil)
	}
	if !d.disableResetPins {
		d.hardwareResetPulse()
	}

	d.hifMutex.Lock()
	d.resetStateLocked()

	err := d.spiInit()
	if err == nil {
		var chipID uint32
		chipID, err = d.readChipIDLocked()
		if err == nil && (chipID&0xFFF00000) != 0x300000 {
			err = d.chipResetAndHaltLocked()
			if err == nil {
				err = d.spiInit()
			}
		}
	}
	if err == nil {
		// Disable all ROM interrupts (disables ROM UART in 2B0/3A0).
		err = d.writeRegister(regROMIntr, 0)
	}
	if err == nil {
		d.downloadMode = true
	}

	d.hifMutex.Unlock()
	d.pollMutex.Unlock()
	return err
}

func (d *Device[SPIT, PinT, CacheT]) chipResetAndHaltLocked() error {
	if err := d.hwChipWakeLocked(); err != nil {
		return err
	}
	if err := d.writeRegister(regGlbReset0, 0); err != nil {
		return err
	}
	time.Sleep(50 * time.Millisecond)
	if err := d.spiInit(); err != nil {
		return err
	}
	return d.haltLocked()
}

// Halt halts the WINC internal Cortus/ARM CPU.
func (d *Device[SPIT, PinT, CacheT]) Halt() error {
	d.hifMutex.Lock()
	err := d.haltLocked()
	d.hifMutex.Unlock()
	return err
}

func (d *Device[SPIT, PinT, CacheT]) haltLocked() error {
	reg, err := d.readRegister(regBootReset)
	if err != nil {
		return err
	}
	if err = d.writeRegister(regBootReset, reg|nbit0); err != nil {
		return err
	}
	reg, err = d.readRegister(regGlbReset0)
	if err != nil {
		return err
	}
	if reg&nbit10 != 0 {
		reg &^= nbit10
		if err = d.writeRegister(regGlbReset0, reg); err != nil {
			return err
		}
		_, err = d.readRegister(regGlbReset0)
	}
	return err
}

func (d *Device[SPIT, PinT, CacheT]) readChipIDLocked() (uint32, error) {
	if d.chipID != 0 {
		return d.chipID, nil
	}

	chipID, err := d.readRegister(regChipID)
	if err != nil {
		return 0, err
	}
	rfRevID, err := d.readRegister(regRFRevID)
	if err != nil {
		return 0, err
	}

	switch chipID {
	case 0x1002A0:
		if rfRevID != 0x1 {
			chipID = 0x1002A1
		}
	case 0x1002B0:
		switch rfRevID {
		case 3:
			// 0x1002B0
		case 4:
			chipID = 0x1002B1
		default:
			chipID = 0x1002B2
		}
	case 0x1000F0:
		if chipID, err = d.readRegister(regAltChipID); err != nil {
			return 0, err
		}
	}

	chipID &^= 0x0F0000
	chipID |= 0x050000
	d.chipID = chipID
	return chipID, nil
}

func (d *Device[SPIT, PinT, CacheT]) waitForBootromLocked() error {
	deadline := time.Now().Add(bootromTimeout)
	for {
		val, err := d.readRegister(regEfuseRead)
		if err == nil && val&nbit31 != 0 {
			break
		}
		if time.Now().After(deadline) {
			return ErrBootromTimeout
		}
		time.Sleep(time.Millisecond)
	}

	waitHost, err := d.readRegister(regWaitHost)
	if err != nil {
		return err
	}
	if waitHost&nbit0 == 0 {
		deadline = time.Now().Add(bootromTimeout)
		for {
			boot, rerr := d.readRegister(regBootrom)
			if rerr == nil && boot == finishBootROM {
				break
			}
			if time.Now().After(deadline) {
				return ErrBootromTimeout
			}
			time.Sleep(time.Millisecond)
		}
	}

	if err = d.writeRegister(regState, driverVersionHandshake); err != nil {
		return err
	}

	var gpReg1 uint32
	if d.mode == ModeEthernet {
		gpReg1 |= haveEthernetModeBit
	}
	if (d.chipID & 0xFFF) >= rev3A0 {
		gpReg1 |= haveUsePMUBit
	}
	if err = d.applyChipConfigLocked(gpReg1); err != nil {
		return err
	}

	return d.writeRegister(regBootrom, startFirmware)
}

func (d *Device[SPIT, PinT, CacheT]) applyChipConfigLocked(conf uint32) error {
	conf |= haveReserved1Bit
	deadline := time.Now().Add(bootromTimeout)
	for {
		if err := d.writeRegister(regGPReg1, conf); err != nil {
			return err
		}
		val, err := d.readRegister(regGPReg1)
		if err == nil && val == conf {
			return nil
		}
		if time.Now().After(deadline) {
			return ErrBootromTimeout
		}
		time.Sleep(time.Millisecond)
	}
}

func (d *Device[SPIT, PinT, CacheT]) waitForFirmwareStartLocked() error {
	deadline := time.Now().Add(firmwareStartTimeout)
	for {
		val, err := d.readRegister(regState)
		if err == nil && val == finishInitState {
			break
		}
		if time.Now().After(deadline) {
			return ErrFirmwareTimeout
		}
		time.Sleep(2 * time.Millisecond)
	}
	return d.writeRegister(regState, 0)
}

func (d *Device[SPIT, PinT, CacheT]) enableChipInterruptsLocked() error {
	mux, err := d.readRegister(regPinMux0)
	if err != nil {
		return ErrInterruptInitFailed
	}
	mux |= nbit8
	if err = d.writeRegister(regPinMux0, mux); err != nil {
		return ErrInterruptInitFailed
	}

	intr, err := d.readRegister(regIntrEnable)
	if err != nil {
		return ErrInterruptInitFailed
	}
	intr |= nbit16
	if err = d.writeRegister(regIntrEnable, intr); err != nil {
		return ErrInterruptInitFailed
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) readFirmwareInfoLocked() error {
	d.fwInfo = FirmwareInfo{ChipID: d.chipID}

	gp2, err := d.readRegister(regGPReg2)
	if err == nil && gp2 != 0 {
		// tstrGpRegs: u32Mac_efuse_mib (4), u32Firmware_Ota_rev (4).
		gpBuf := d.rxScratch[:8]
		if err = d.readBlock(gp2|ahbDataMemBase, gpBuf); err == nil {
			revOff := binary.LittleEndian.Uint32(gpBuf[4:8]) & 0xFFFF
			if revOff != 0 {
				// tstrM2mRev: u32Chipid(4), fwMaj(1), fwMin(1), fwPatch(1),
				// drvMaj(1), drvMin(1), drvPatch(1), BuildDate[12], BuildTime[9], pad(1), u16FirmwareSvnNum(2) -> 34..40 bytes.
				revBuf := d.rxScratch[:40]
				clear(revBuf)
				if err = d.readBlock(revOff|ahbDataMemBase, revBuf); err == nil && revBuf[4] != 0 {
					d.fwInfo.FirmwareMajor = revBuf[4]
					d.fwInfo.FirmwareMinor = revBuf[5]
					d.fwInfo.FirmwarePatch = revBuf[6]
					d.fwInfo.DriverMajor = revBuf[7]
					d.fwInfo.DriverMinor = revBuf[8]
					d.fwInfo.DriverPatch = revBuf[9]
					d.fwInfo.SVNRevision = binary.LittleEndian.Uint16(revBuf[32:34])
					return nil
				}
			}
		}
	}

	// Fallback for 19.3.0 / minimal environments via NMI_REV_REG.
	reg, err := d.readRegister(regRev)
	if err != nil {
		return err
	}
	if reg == ateFWIsUpValue {
		reg, err = d.readRegister(regRevATE)
		if err != nil {
			return err
		}
	}
	fwWord := uint16(reg)
	drvWord := uint16(reg >> 16)
	d.fwInfo.FirmwareMajor = uint8(fwWord >> 8)
	d.fwInfo.FirmwareMinor = uint8((fwWord >> 4) & 0x0F)
	d.fwInfo.FirmwarePatch = uint8(fwWord & 0x0F)
	d.fwInfo.DriverMajor = uint8(drvWord >> 8)
	d.fwInfo.DriverMinor = uint8((drvWord >> 4) & 0x0F)
	d.fwInfo.DriverPatch = uint8(drvWord & 0x0F)
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) chipWakeLocked() error {
	if d.rxDone != 0 {
		return nil
	}
	if d.chipSleepCnt == 0 && d.sleepMode != PowerSaveDisabled {
		if err := d.hwChipWakeLocked(); err != nil {
			return err
		}
	}
	d.chipSleepCnt++
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) hwChipWakeLocked() error {
	reg, err := d.readRegister(regHostCort)
	if err != nil {
		return err
	}
	if reg&nbit0 == 0 {
		if err = d.writeRegister(regHostCort, reg|nbit0); err != nil {
			return err
		}
	}

	reg, err = d.readRegister(regWakeClock)
	if err != nil {
		return err
	}
	if reg&nbit1 == 0 {
		if err = d.writeRegister(regWakeClock, reg|nbit1); err != nil {
			return err
		}
	}

	for trial := 0; trial <= 6; trial++ {
		clk, rerr := d.readRegister(regClocksEn)
		if rerr != nil {
			return rerr
		}
		if clk&nbit2 != 0 {
			return nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return ErrChipWakeFailed
}

func (d *Device[SPIT, PinT, CacheT]) chipSleepCancelLocked() {
	if d.rxDone != 0 {
		return
	}
	if d.chipSleepCnt > 0 {
		d.chipSleepCnt--
	}
}

func (d *Device[SPIT, PinT, CacheT]) chipSleepLocked() error {
	if d.rxDone != 0 {
		return nil
	}
	if d.chipSleepCnt > 0 {
		d.chipSleepCnt--
	}
	if d.chipSleepCnt == 0 && d.sleepMode != PowerSaveDisabled {
		return d.hwChipSleepLocked()
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) hwChipSleepLocked() error {
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		reg, err := d.readRegister(regCortHost)
		if err != nil {
			return err
		}
		if reg&nbit0 == 0 {
			break
		}
		if time.Now().After(deadline) {
			return ErrTimeout
		}
	}

	reg, err := d.readRegister(regWakeClock)
	if err != nil {
		return err
	}
	if reg&nbit1 != 0 {
		if err = d.writeRegister(regWakeClock, reg&^nbit1); err != nil {
			return err
		}
	}

	reg, err = d.readRegister(regHostCort)
	if err != nil {
		return err
	}
	if reg&nbit0 != 0 {
		if err = d.writeRegister(regHostCort, reg&^nbit0); err != nil {
			return err
		}
	}
	return nil
}

func (d *Device[SPIT, PinT, CacheT]) setRxDoneLocked() error {
	d.rxDone = 0
	reg, err := d.readRegister(regRcvCtrl0)
	if err != nil {
		return err
	}
	return d.writeRegister(regRcvCtrl0, reg|nbit1)
}

func (d *Device[SPIT, PinT, CacheT]) hifReceiveLocked(addr uint32, dst []byte, done bool) error {
	if addr == 0 || len(dst) == 0 {
		if done {
			return d.setRxDoneLocked()
		}
		return ErrBadArgument
	}

	length := uint32(len(dst))
	if length > d.rxSize {
		return ErrMessageTooLong
	}
	if addr < d.rxAddr || (addr+length) > (d.rxAddr+d.rxSize) {
		return ErrMessageTooLong
	}

	if err := d.readBlock(addr, dst); err != nil {
		return err
	}

	if (addr+length) >= (d.rxAddr+d.rxSize) || done {
		return d.setRxDoneLocked()
	}
	return nil
}

// hifAllocateTxLocked wakes the chip, announces an outgoing HIF message of
// totalLen bytes, and returns the chip's allocated DMA buffer address.
func (d *Device[SPIT, PinT, CacheT]) hifAllocateTxLocked(group GroupID, opcode OpcodeID, totalLen uint16) (uint32, error) {
	if totalLen > hifMaxPacketSize {
		return 0, ErrMessageTooLong
	}
	if err := d.chipWakeLocked(); err != nil {
		return 0, err
	}

	stateReg := uint32(group) | (uint32(opcode) << 8) | (uint32(totalLen) << 16)
	if err := d.writeRegister(regState, stateReg); err != nil {
		d.chipSleepCancelLocked()
		return 0, err
	}
	if err := d.writeRegister(regRcvCtrl2, nbit1); err != nil {
		d.chipSleepCancelLocked()
		return 0, err
	}

	var dmaAddr uint32
	for cnt := 0; cnt < 1000; cnt++ {
		reg, err := d.readRegister(regRcvCtrl2)
		if err != nil {
			d.chipSleepCancelLocked()
			return 0, err
		}
		if cnt >= 500 {
			time.Sleep(time.Millisecond)
		}
		if reg&nbit1 == 0 {
			dmaAddr, err = d.readRegister(regRcvCtrl4)
			if err != nil {
				d.chipSleepCancelLocked()
				return 0, err
			}
			break
		}
	}

	if dmaAddr == 0 {
		_ = d.chipSleepLocked()
		return 0, ErrChipMemAlloc
	}
	return dmaAddr, nil
}

func (d *Device[SPIT, PinT, CacheT]) hifCommitTxLocked(dmaAddr uint32) error {
	if err := d.writeRegister(regRcvCtrl3, (dmaAddr<<2)|nbit1); err != nil {
		d.chipSleepCancelLocked()
		return err
	}
	return d.chipSleepLocked()
}

func (d *Device[SPIT, PinT, CacheT]) hifSend(group GroupID, opcode OpcodeID, ctrl, data []byte, dataOffset uint16) error {
	totalLen := uint16(hifHeaderOffset)
	if len(data) > 0 {
		totalLen += dataOffset + uint16(len(data))
	} else {
		totalLen += uint16(len(ctrl))
	}
	if totalLen > hifMaxPacketSize {
		return ErrMessageTooLong
	}

	d.hifMutex.Lock()
	if !d.initialized {
		d.hifMutex.Unlock()
		return ErrNotInitialized
	}

	dmaAddr, err := d.hifAllocateTxLocked(group, opcode, totalLen)
	if err != nil {
		d.hifMutex.Unlock()
		return err
	}

	if d.debug {
		debugLogHif("TX", group, opcode&^opcodeReqDataPkt, totalLen, dmaAddr)
	}

	hdr := d.hifHdrBuf[:hifHeaderOffset]
	hdr[0] = byte(group)
	hdr[1] = byte(opcode &^ opcodeReqDataPkt)
	binary.LittleEndian.PutUint16(hdr[2:4], totalLen)
	hdr[4] = 0
	hdr[5] = 0
	hdr[6] = 0
	hdr[7] = 0

	currAddr := dmaAddr
	if err = d.writeBlock(currAddr, hdr); err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return err
	}
	currAddr += hifHeaderOffset

	if len(ctrl) > 0 {
		if err = d.writeBlock(currAddr, ctrl); err != nil {
			d.chipSleepCancelLocked()
			d.hifMutex.Unlock()
			return err
		}
		currAddr += uint32(len(ctrl))
	}

	if len(data) > 0 {
		currAddr += uint32(dataOffset) - uint32(len(ctrl))
		if err = d.writeBlock(currAddr, data); err != nil {
			d.chipSleepCancelLocked()
			d.hifMutex.Unlock()
			return err
		}
	}

	err = d.hifCommitTxLocked(dmaAddr)
	d.hifMutex.Unlock()
	return err
}

// Poll services pending HIF events and incoming Ethernet frames from the WINC.
// It is safe to call from a dedicated polling goroutine.
func (d *Device[SPIT, PinT, CacheT]) Poll() error {
	d.pollMutex.Lock()
	err := d.poll()
	d.pollMutex.Unlock()
	return err
}

// service drives the bus once when no dedicated polling goroutine holds
// pollMutex, otherwise it yields briefly.
func (d *Device[SPIT, PinT, CacheT]) service() {
	if d.pollMutex.TryLock() {
		_ = d.poll()
		d.pollMutex.Unlock()
	}
	time.Sleep(time.Millisecond)
}

func (d *Device[SPIT, PinT, CacheT]) poll() error {
	if !d.initialized {
		return nil
	}

	// Fast-path skip when GPIO IRQ is active and neither an edge was latched
	// nor the active-low IRQN line is currently asserted.
	if !d.disableIRQ && d.irqPending.Load() == 0 && d.irq.Get() {
		return nil
	}

	for i := 0; i < maxFramesPerPoll; i++ {
		if d.irqPending.Load() > 0 {
			d.irqPending.Add(^uint32(0))
		}

		more, err := d.pollOne()
		if err != nil {
			if d.debug {
				debugLogErr("[WINC] poll error: ", err)
			}
			return err
		}
		if !more {
			break
		}
	}
	return nil
}

type deferredCallback struct {
	hasRx     bool
	rxFrame   device.RxFrame
	rxCb      func(frame device.RxFrame)
	hasLink   bool
	linkUp    bool
	linkCb    func(up bool)
	notifyNet bool
}

func (d *Device[SPIT, PinT, CacheT]) pollOne() (bool, error) {
	d.hifMutex.Lock()
	if !d.initialized || d.rxHeld {
		d.hifMutex.Unlock()
		return false, nil
	}

	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return false, err
	}

	reg, err := d.readRegister(regRcvCtrl0)
	if err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return false, err
	}

	if reg&nbit0 == 0 {
		// No interrupt pending on the WINC.
		_ = d.chipSleepLocked()
		d.hifMutex.Unlock()
		return false, nil
	}

	// Clear RX interrupt bit.
	reg &^= nbit0
	if err = d.writeRegister(regRcvCtrl0, reg); err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return false, err
	}
	d.rxDone = 1

	size := uint16((reg >> 2) & 0xFFF)
	if size < hifHeaderOffset {
		_ = d.setRxDoneLocked()
		_ = d.chipSleepLocked()
		d.hifMutex.Unlock()
		return false, ErrCorruptPacket
	}

	address, err := d.readRegister(regRcvCtrl1)
	if err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return false, err
	}

	d.rxAddr = address
	d.rxSize = uint32(size)

	hdr := d.spiRspBuf[:4]
	if err = d.readBlock(address, hdr); err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return false, err
	}

	group := GroupID(hdr[0])
	opcode := OpcodeID(hdr[1])
	length := binary.LittleEndian.Uint16(hdr[2:4])

	if length < hifHeaderOffset || (size > length && (size-length) > 4) || length > size+4 {
		_ = d.setRxDoneLocked()
		_ = d.chipSleepLocked()
		d.hifMutex.Unlock()
		return false, ErrCorruptPacket
	}

	if d.debug {
		debugLogHif("RX", group, opcode, length, address)
	}

	d.pollCb = deferredCallback{}
	payloadLen := length - hifHeaderOffset
	payloadAddr := address + hifHeaderOffset

	if group == GroupWIFI {
		err = d.handleWifiPacketLocked(opcode, payloadLen, payloadAddr)
	} else if group == GroupIP {
		err = d.handleIPPacketLocked(opcode, payloadLen, payloadAddr)
	}

	if !d.rxHeld {
		if d.rxDone != 0 {
			if rerr := d.setRxDoneLocked(); err == nil && rerr != nil {
				err = rerr
			}
		}
		if serr := d.chipSleepLocked(); err == nil && serr != nil {
			err = serr
		}
	}

	hasLink := d.pollCb.hasLink
	linkUp := d.pollCb.linkUp
	linkCb := d.pollCb.linkCb
	hasRx := d.pollCb.hasRx
	rxCb := d.pollCb.rxCb
	rxFrame := d.pollCb.rxFrame
	notifyNet := d.pollCb.notifyNet
	d.pollCb = deferredCallback{}

	// Release hifMutex before invoking user callbacks so callbacks can safely
	// enqueue work or trigger SendEthernet without lock contention or deadlock.
	d.hifMutex.Unlock()

	if notifyNet {
		netNotify()
	}
	if hasLink && linkCb != nil {
		linkCb(linkUp)
	}
	if hasRx && rxCb != nil {
		rxCb(rxFrame)
	}

	return true, err
}

// ReadRegister reads a 32-bit WINC register directly.
func (d *Device[SPIT, PinT, CacheT]) ReadRegister(address uint32) (uint32, error) {
	d.hifMutex.Lock()
	val, err := d.readRegister(address)
	d.hifMutex.Unlock()
	return val, err
}

// WriteRegister writes a 32-bit WINC register directly.
func (d *Device[SPIT, PinT, CacheT]) WriteRegister(address, value uint32) error {
	d.hifMutex.Lock()
	err := d.writeRegister(address, value)
	d.hifMutex.Unlock()
	return err
}

// ReadBlock reads a block from WINC memory directly.
func (d *Device[SPIT, PinT, CacheT]) ReadBlock(address uint32, dst []byte) error {
	d.hifMutex.Lock()
	err := d.readBlock(address, dst)
	d.hifMutex.Unlock()
	return err
}

// WriteBlock writes a block to WINC memory directly.
func (d *Device[SPIT, PinT, CacheT]) WriteBlock(address uint32, src []byte) error {
	d.hifMutex.Lock()
	err := d.writeBlock(address, src)
	d.hifMutex.Unlock()
	return err
}
