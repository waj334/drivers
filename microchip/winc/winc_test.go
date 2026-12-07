package winc

import (
	"cache"
	"context"
	"encoding/binary"
	"net/device"
	"pool"
	"runtime"
	"testing"
	"time"

	"pkg.si-go.dev/chip/core/hal/pin"
	"pkg.si-go.dev/chip/core/hal/spi"
)

// fakePin implements pin.Pin[*fakePin] with zero heap allocations.
type fakePin struct {
	level   bool
	mode    pin.Mode
	irqMode pin.IRQMode
	handler pin.InterruptHandler[*fakePin]
}

func (p *fakePin) High()                         { p.Set(true) }
func (p *fakePin) Low()                          { p.Set(false) }
func (p *fakePin) Toggle()                       { p.Set(!p.level) }
func (p *fakePin) Get() bool                     { return p.level }
func (p *fakePin) SetMode(m pin.Mode)            { p.mode = m }
func (p *fakePin) GetMode() pin.Mode             { return p.mode }
func (p *fakePin) SetOutputMode(pin.OutputMode)  {}
func (p *fakePin) GetOutputMode() pin.OutputMode { return 0 }
func (p *fakePin) SetSpeedMode(pin.SpeedMode)    {}
func (p *fakePin) GetSpeedMode() pin.SpeedMode   { return 0 }
func (p *fakePin) SetPullMode(pin.PullMode)      {}
func (p *fakePin) GetPullMode() pin.PullMode     { return 0 }
func (p *fakePin) ClearInterrupt()               {}
func (p *fakePin) SetInterrupt(mode pin.IRQMode, fn pin.InterruptHandler[*fakePin]) {
	p.irqMode = mode
	p.handler = fn
}
func (p *fakePin) Set(on bool) {
	wasHigh := p.level
	p.level = on
	if wasHigh && !on && p.handler != nil {
		p.handler(p)
	}
}

const (
	simDataBase = ahbDataMemBase // 0x30000
	simDataSize = 4096
	simHifTx    = 0xD0000
	simHifRx    = 0xD0800
	simHifSize  = 2048
)

type simSPIPhase uint8

const (
	simPhaseIdle simSPIPhase = iota
	simPhaseCmdResp
	simPhaseReadData
	simPhaseWriteData
	simPhaseWriteResp
)

type simRxEvent struct {
	group   GroupID
	opcode  OpcodeID
	len     uint16
	payload [256]byte
}

// fakeWINCChip emulates an ATWINC1500 rev 3A0 SPI slave in memory with zero heap allocations.
type fakeWINCChip struct {
	irqPin *fakePin

	crcEnabled bool
	pktSize    int

	phase        simSPIPhase
	pendingCmd   byte
	pendingAddr  uint32
	pendingLen   int
	pendingClock bool
	pendingErr   byte

	rspQueue [8]byte
	rspPos   int
	rspLen   int

	ioOffset       int
	expectPktHdr   bool
	expectWriteCrc int

	// Simulated registers.
	spiProto   uint32
	gpReg1     uint32
	stateReg   uint32
	bootromReg uint32
	pinMux0    uint32
	intrEnable uint32
	rcvCtrl0   uint32
	rcvCtrl1   uint32
	rcvCtrl2   uint32
	rcvCtrl3   uint32
	rcvCtrl4   uint32
	wakeClock  uint32
	hostCort   uint32
	clocksEn   uint32
	gpioDir    uint32
	gpioOut    uint32
	gpioIn     uint32
	pullupCtrl uint32
	romIntr    uint32
	glbReset0  uint32
	bootReset  uint32

	dataMem [simDataSize]byte
	txMem   [simHifSize]byte
	rxMem   [simHifSize]byte

	// Recorded last HIF TX message.
	lastTxGroup  GroupID
	lastTxOpcode OpcodeID
	lastTxLen    uint16
	txCount      int
	ethTxCount   int
	lastEthFrame [128]byte
	lastEthLen   int

	// Queued HIF RX events (ring buffer).
	rxQueue [8]simRxEvent
	rxHead  int
	rxTail  int
	rxCount int

	// Simulator scratch buffers to avoid heap allocations during zero-alloc tests.
	regTmp       [4]byte
	ethRxScratch [256]byte
	evScratch    [64]byte
}

func (c *fakeWINCChip) reset(irq *fakePin) {
	c.irqPin = irq
	c.crcEnabled = true
	c.pktSize = 1024
	c.phase = simPhaseIdle
	c.pendingCmd = 0
	c.pendingAddr = 0
	c.pendingLen = 0
	c.pendingClock = false
	c.pendingErr = 0
	c.rspPos = 0
	c.rspLen = 0
	c.ioOffset = 0
	c.expectPktHdr = false
	c.expectWriteCrc = 0

	c.spiProto = 0x0C | (2 << 4) // CRC enabled, 1K packet size
	c.gpReg1 = 0
	c.stateReg = 0
	c.bootromReg = finishBootROM
	c.pinMux0 = 0
	c.intrEnable = 0
	c.rcvCtrl0 = 0
	c.rcvCtrl1 = 0
	c.rcvCtrl2 = 0
	c.rcvCtrl3 = 0
	c.rcvCtrl4 = 0
	c.wakeClock = 0
	c.hostCort = 0
	c.clocksEn = nbit2
	c.gpioDir = 0
	c.gpioOut = 0
	c.gpioIn = 0
	c.pullupCtrl = 0
	c.romIntr = 0
	c.glbReset0 = nbit10
	c.bootReset = 0

	clear(c.dataMem[:])
	clear(c.txMem[:])
	clear(c.rxMem[:])
	clear(c.lastEthFrame[:])

	c.lastTxGroup = 0
	c.lastTxOpcode = 0
	c.lastTxLen = 0
	c.txCount = 0
	c.ethTxCount = 0
	c.lastEthLen = 0
	c.rxHead = 0
	c.rxTail = 0
	c.rxCount = 0

	if irq != nil {
		irq.level = true // Active-low IRQN idle high
	}

	// Populate tstrGpRegs at 0x30100:
	//   u32Mac_efuse_mib: OTP MAC @ 0x0200 (upper 16), working MAC @ 0x0210 (lower 16)
	//   u32Firmware_Ota_rev: active tstrM2mRev @ 0x0220
	binary.LittleEndian.PutUint32(c.dataMem[0x100:0x104], (0x0200<<16)|0x0210)
	binary.LittleEndian.PutUint32(c.dataMem[0x104:0x108], 0x0220)

	// OTP MAC: f8:f0:05:aa:bb:cc
	c.dataMem[0x200] = 0xF8
	c.dataMem[0x201] = 0xF0
	c.dataMem[0x202] = 0x05
	c.dataMem[0x203] = 0xAA
	c.dataMem[0x204] = 0xBB
	c.dataMem[0x205] = 0xCC

	// Working MAC: 02:11:22:33:44:55
	c.dataMem[0x210] = 0x02
	c.dataMem[0x211] = 0x11
	c.dataMem[0x212] = 0x22
	c.dataMem[0x213] = 0x33
	c.dataMem[0x214] = 0x44
	c.dataMem[0x215] = 0x55

	// tstrM2mRev at 0x30220: chipID=0x1503A0, fw=19.7.7, minDrv=19.3.0, svn=1234.
	binary.LittleEndian.PutUint32(c.dataMem[0x220:0x224], 0x1503A0)
	c.dataMem[0x224] = 19
	c.dataMem[0x225] = 7
	c.dataMem[0x226] = 7
	c.dataMem[0x227] = 19
	c.dataMem[0x228] = 3
	c.dataMem[0x229] = 0
	binary.LittleEndian.PutUint16(c.dataMem[0x240:0x242], 1234)
}

func (c *fakeWINCChip) SetMode(spi.Mode) error                 { return nil }
func (c *fakeWINCChip) SetFrequency(hz uint32) (uint32, error) { return hz, nil }

func (c *fakeWINCChip) Transfer(tx, rx []byte) error {
	if _, err := c.Write(tx); err != nil {
		return err
	}
	_, err := c.Read(rx)
	return err
}

func (c *fakeWINCChip) Write(b []byte) (int, error) {
	if c.phase == simPhaseWriteData {
		return c.handleDataWrite(b)
	}

	// Command packet.
	if len(b) < 4 {
		return 0, ErrBusFail
	}
	cmd := b[0]
	expLen := 4
	switch cmd {
	case cmdDMAExtWrite, cmdDMAExtRead, cmdInternalWrite:
		expLen = 7
	case cmdDMASingleWrite:
		expLen = 8
	}

	if c.crcEnabled {
		if len(b) != expLen+1 {
			c.queueCmdResp(cmd, byte(busErrCmdCRC7), true)
			return len(b), nil
		}
		wantCRC := crc7(b[:expLen]) << 1
		if b[expLen] != wantCRC {
			c.queueCmdResp(cmd, byte(busErrCmdCRC7), false)
			return len(b), nil
		}
	} else if len(b) != expLen {
		c.queueCmdResp(cmd, byte(busErrUnsupportedCmd), false)
		return len(b), nil
	}

	c.pendingCmd = cmd
	c.pendingErr = 0
	c.pendingClock = false

	switch cmd {
	case cmdSoftReset:
		c.queueCmdResp(cmd, 0x00, true)

	case cmdInternalRead:
		c.pendingClock = b[1]&0x80 != 0
		addr := (uint32(b[1]&0x7F) << 8) | uint32(b[2])
		c.pendingAddr = addr
		c.pendingLen = 4
		c.queueCmdResp(cmd, 0x00, false)

	case cmdDMASingleRead:
		addr := (uint32(b[1]) << 16) | (uint32(b[2]) << 8) | uint32(b[3])
		c.pendingAddr = addr
		c.pendingLen = 4
		c.queueCmdResp(cmd, 0x00, false)

	case cmdInternalWrite:
		c.pendingClock = b[1]&0x80 != 0
		addr := (uint32(b[1]&0x7F) << 8) | uint32(b[2])
		val := binary.BigEndian.Uint32(b[3:7])
		c.writeReg(addr, val)
		c.queueCmdResp(cmd, 0x00, false)

	case cmdDMASingleWrite:
		addr := (uint32(b[1]) << 16) | (uint32(b[2]) << 8) | uint32(b[3])
		val := binary.BigEndian.Uint32(b[4:8])
		c.writeReg(addr, val)
		if addr == regGlbReset0 && val == 0 {
			// Global SoC reset restores default SPI protocol (CRC enabled, 1K burst).
			c.spiProto = 0x0C | (2 << 4)
			c.crcEnabled = true
			c.pktSize = 1024
			c.phase = simPhaseIdle
		} else {
			c.queueCmdResp(cmd, 0x00, false)
		}

	case cmdDMAExtRead:
		addr := (uint32(b[1]) << 16) | (uint32(b[2]) << 8) | uint32(b[3])
		sz := (int(b[4]) << 16) | (int(b[5]) << 8) | int(b[6])
		c.pendingAddr = addr
		c.pendingLen = sz
		c.queueCmdResp(cmd, 0x00, false)

	case cmdDMAExtWrite:
		addr := (uint32(b[1]) << 16) | (uint32(b[2]) << 8) | uint32(b[3])
		sz := (int(b[4]) << 16) | (int(b[5]) << 8) | int(b[6])
		c.pendingAddr = addr
		c.pendingLen = sz
		c.queueCmdResp(cmd, 0x00, false)
	}

	return len(b), nil
}

func (c *fakeWINCChip) queueCmdResp(cmd, status byte, extraZero bool) {
	c.pendingErr = status
	c.rspPos = 0
	c.rspLen = 0
	if extraZero {
		c.rspQueue[c.rspLen] = 0x00
		c.rspLen++
	}
	c.rspQueue[c.rspLen] = cmd
	c.rspLen++
	c.rspQueue[c.rspLen] = status
	c.rspLen++
	c.phase = simPhaseCmdResp
}

func (c *fakeWINCChip) handleDataWrite(b []byte) (int, error) {
	if c.expectWriteCrc > 0 {
		c.expectWriteCrc -= len(b)
		if c.expectWriteCrc <= 0 && c.ioOffset >= c.pendingLen {
			c.finishWritePhase()
		}
		return len(b), nil
	}

	if c.expectPktHdr {
		if len(b) != 1 || b[0]&0xF0 != 0xF0 {
			return 0, ErrBusFail
		}
		c.expectPktHdr = false
		return 1, nil
	}

	c.writeMem(c.pendingAddr+uint32(c.ioOffset), b)
	c.ioOffset += len(b)

	if c.crcEnabled {
		c.expectWriteCrc = 2
		c.expectPktHdr = true
	} else if c.ioOffset < c.pendingLen {
		c.expectPktHdr = true
	} else {
		c.finishWritePhase()
	}
	return len(b), nil
}

func (c *fakeWINCChip) finishWritePhase() {
	c.rspPos = 0
	if c.crcEnabled {
		c.rspQueue[0] = 0xC3
		c.rspQueue[1] = 0x00
		c.rspLen = 2
	} else {
		c.rspQueue[0] = 0x00
		c.rspQueue[1] = 0xC3
		c.rspQueue[2] = 0x00
		c.rspLen = 3
	}
	c.phase = simPhaseWriteResp
}

func (c *fakeWINCChip) Read(b []byte) (int, error) {
	switch c.phase {
	case simPhaseCmdResp:
		for i := range b {
			if c.rspPos < c.rspLen {
				b[i] = c.rspQueue[c.rspPos]
				c.rspPos++
			} else {
				b[i] = 0
			}
		}
		if c.rspPos >= c.rspLen {
			if c.pendingErr != 0 {
				c.phase = simPhaseIdle
				return len(b), nil
			}
			switch c.pendingCmd {
			case cmdInternalRead, cmdDMASingleRead, cmdDMAExtRead:
				c.phase = simPhaseReadData
				c.ioOffset = 0
				c.expectPktHdr = true
			case cmdDMAExtWrite:
				c.phase = simPhaseWriteData
				c.ioOffset = 0
				c.expectPktHdr = true
				c.expectWriteCrc = 0
			default:
				c.phase = simPhaseIdle
			}
		}
		return len(b), nil

	case simPhaseReadData:
		if c.expectPktHdr && len(b) == 1 {
			b[0] = dataSeqLast
			c.expectPktHdr = false
			return 1, nil
		}
		if c.ioOffset < c.pendingLen {
			if c.pendingCmd == cmdInternalRead || c.pendingCmd == cmdDMASingleRead {
				val := c.readReg(c.pendingAddr)
				binary.LittleEndian.PutUint32(c.regTmp[:], val)
				end := c.ioOffset + len(b)
				if end > len(c.regTmp) {
					end = len(c.regTmp)
				}
				copy(b, c.regTmp[c.ioOffset:end])
			} else {
				c.readMem(c.pendingAddr+uint32(c.ioOffset), b)
			}
			c.ioOffset += len(b)
			if c.ioOffset >= c.pendingLen && (c.pendingClock || !c.crcEnabled) {
				c.phase = simPhaseIdle
			} else if c.ioOffset < c.pendingLen {
				c.expectPktHdr = true
			}
			return len(b), nil
		}
		// Trailing 2-byte dummy CRC16 on clocked reads when CRC is enabled.
		clear(b)
		c.phase = simPhaseIdle
		return len(b), nil

	case simPhaseWriteResp:
		copy(b, c.rspQueue[:len(b)])
		c.phase = simPhaseIdle
		return len(b), nil

	default:
		clear(b)
		return len(b), nil
	}
}

func (c *fakeWINCChip) readReg(addr uint32) uint32 {
	switch addr {
	case regSPIProto:
		return c.spiProto
	case regChipID:
		return 0x1503A0
	case regRFRevID:
		return 0x1
	case regEfuseRead:
		return nbit31
	case regWaitHost:
		return 0
	case regBootrom:
		return c.bootromReg
	case regState:
		return c.stateReg
	case regGPReg1:
		return c.gpReg1
	case regGPReg2:
		return 0x0100
	case regPinMux0:
		return c.pinMux0
	case regIntrEnable:
		return c.intrEnable
	case regRcvCtrl0:
		return c.rcvCtrl0
	case regRcvCtrl1:
		return c.rcvCtrl1
	case regRcvCtrl2:
		return c.rcvCtrl2
	case regRcvCtrl3:
		return c.rcvCtrl3
	case regRcvCtrl4:
		return c.rcvCtrl4
	case regWakeClock:
		return c.wakeClock
	case regHostCort:
		return c.hostCort
	case regClocksEn:
		return c.clocksEn
	case regCortHost:
		return 0
	case regGPIODir:
		return c.gpioDir
	case regGPIOOut:
		return c.gpioOut
	case regGPIOIn:
		return c.gpioIn
	case regPullupCtrl:
		return c.pullupCtrl
	case regROMIntr:
		return c.romIntr
	case regGlbReset0:
		return c.glbReset0
	case regBootReset:
		return c.bootReset
	default:
		return 0
	}
}

func (c *fakeWINCChip) writeReg(addr, val uint32) {
	switch addr {
	case regSPIProto:
		c.spiProto = val
		c.crcEnabled = (val & 0x0C) != 0
		switch (val >> 4) & 0x7 {
		case 0:
			c.pktSize = 256
		case 1:
			c.pktSize = 512
		case 2:
			c.pktSize = 1024
		case 3:
			c.pktSize = 2048
		case 4:
			c.pktSize = 4096
		default:
			c.pktSize = 8192
		}
	case regGPReg1:
		c.gpReg1 = val
	case regState:
		c.stateReg = val
	case regBootrom:
		c.bootromReg = val
		if val == startFirmware {
			c.stateReg = finishInitState
		}
	case regPinMux0:
		c.pinMux0 = val
	case regIntrEnable:
		c.intrEnable = val
	case regWakeClock:
		c.wakeClock = val
		if val&nbit1 != 0 {
			c.clocksEn |= nbit2
		}
	case regHostCort:
		c.hostCort = val
	case regRcvCtrl2:
		if val&nbit1 != 0 {
			// Immediately grant HIF TX buffer at simHifTx.
			c.rcvCtrl2 = val &^ nbit1
			c.rcvCtrl4 = simHifTx
		} else {
			c.rcvCtrl2 = val
		}
	case regRcvCtrl3:
		c.rcvCtrl3 = val
		if val&nbit1 != 0 {
			c.onHifTxCommit()
		}
	case regRcvCtrl0:
		c.rcvCtrl0 = val
		if val&nbit1 != 0 {
			// Host acknowledged RX Done; advance to next queued event if any.
			c.rcvCtrl0 &^= nbit1
			c.presentNextRx()
		}
	case regGPIODir:
		c.gpioDir = val
	case regGPIOOut:
		c.gpioOut = val
	case regPullupCtrl:
		c.pullupCtrl = val
	case regROMIntr:
		c.romIntr = val
	case regGlbReset0:
		c.glbReset0 = val
	case regBootReset:
		c.bootReset = val
	}
}

func (c *fakeWINCChip) readMem(addr uint32, dst []byte) {
	switch {
	case addr >= simDataBase && int(addr-simDataBase)+len(dst) <= len(c.dataMem):
		off := int(addr - simDataBase)
		copy(dst, c.dataMem[off:off+len(dst)])
	case addr >= simHifTx && int(addr-simHifTx)+len(dst) <= len(c.txMem):
		off := int(addr - simHifTx)
		copy(dst, c.txMem[off:off+len(dst)])
	case addr >= simHifRx && int(addr-simHifRx)+len(dst) <= len(c.rxMem):
		off := int(addr - simHifRx)
		copy(dst, c.rxMem[off:off+len(dst)])
	default:
		clear(dst)
	}
}

func (c *fakeWINCChip) writeMem(addr uint32, src []byte) {
	switch {
	case addr >= simDataBase && int(addr-simDataBase)+len(src) <= len(c.dataMem):
		off := int(addr - simDataBase)
		copy(c.dataMem[off:off+len(src)], src)
	case addr >= simHifTx && int(addr-simHifTx)+len(src) <= len(c.txMem):
		off := int(addr - simHifTx)
		copy(c.txMem[off:off+len(src)], src)
	case addr >= simHifRx && int(addr-simHifRx)+len(src) <= len(c.rxMem):
		off := int(addr - simHifRx)
		copy(c.rxMem[off:off+len(src)], src)
	}
}

func (c *fakeWINCChip) enqueueRx(group GroupID, opcode OpcodeID, payload []byte) {
	if c.rxCount >= len(c.rxQueue) {
		return
	}
	ev := &c.rxQueue[c.rxTail]
	ev.group = group
	ev.opcode = opcode
	ev.len = uint16(len(payload))
	copy(ev.payload[:], payload)
	c.rxTail = (c.rxTail + 1) % len(c.rxQueue)
	c.rxCount++

	if c.rcvCtrl0&nbit0 == 0 {
		c.presentNextRx()
	}
}

func (c *fakeWINCChip) presentNextRx() {
	if c.rxCount == 0 {
		c.rcvCtrl0 = 0
		if c.irqPin != nil {
			c.irqPin.Set(true)
		}
		return
	}

	ev := &c.rxQueue[c.rxHead]
	c.rxHead = (c.rxHead + 1) % len(c.rxQueue)
	c.rxCount--

	totalLen := uint16(hifHeaderOffset) + ev.len
	clear(c.rxMem[:totalLen])
	c.rxMem[0] = byte(ev.group)
	c.rxMem[1] = byte(ev.opcode)
	binary.LittleEndian.PutUint16(c.rxMem[2:4], totalLen)
	copy(c.rxMem[hifHeaderOffset:totalLen], ev.payload[:ev.len])

	c.rcvCtrl1 = simHifRx
	c.rcvCtrl0 = (uint32(totalLen) << 2) | nbit0
	if c.irqPin != nil {
		// Pulse high->low so FallingEdge triggers even for back-to-back events.
		c.irqPin.Set(true)
		c.irqPin.Set(false)
	}
}

func (c *fakeWINCChip) enqueueEthernetRx(frame []byte, offset uint16) {
	buf := c.ethRxScratch[:]
	clear(buf[:int(offset)+len(frame)])
	// tstrM2mIpRsvdPkt: u16PktSz, u16PktOffset (at offset 0..4; frame placed at offset).
	binary.LittleEndian.PutUint16(buf[0:2], uint16(len(frame)))
	binary.LittleEndian.PutUint16(buf[2:4], offset)
	copy(buf[offset:], frame)
	c.enqueueRx(GroupWIFI, OpcodeWifiRespEthernetRxPacket, buf[:int(offset)+len(frame)])
}

func (c *fakeWINCChip) onHifTxCommit() {
	c.txCount++
	c.lastTxGroup = GroupID(c.txMem[0])
	c.lastTxOpcode = OpcodeID(c.txMem[1])
	c.lastTxLen = binary.LittleEndian.Uint16(c.txMem[2:4])

	if c.lastTxGroup != GroupWIFI {
		return
	}

	switch c.lastTxOpcode {
	case OpcodeWifiReqSendEthernetPacket:
		pktSz := int(binary.LittleEndian.Uint16(c.txMem[hifHeaderOffset : hifHeaderOffset+2]))
		hdrLen := binary.LittleEndian.Uint16(c.txMem[hifHeaderOffset+2 : hifHeaderOffset+4])
		if hdrLen == EthernetHeaderLength && pktSz <= len(c.lastEthFrame) {
			copy(c.lastEthFrame[:pktSz], c.txMem[ethernetHeaderOffset:ethernetHeaderOffset+pktSz])
			c.lastEthLen = pktSz
			c.ethTxCount++
		}

	case OpcodeWifiReqConn, OpcodeWifiReqConnect:
		// Simulate immediate WPA2 association success.
		st := c.evScratch[:4]
		clear(st)
		st[0] = byte(WifiStateConnected)
		c.enqueueRx(GroupWIFI, OpcodeWifiRespConStateChanged, st)

	case OpcodeWifiReqDisconnect:
		st := c.evScratch[:4]
		clear(st)
		st[0] = byte(WifiStateDisconnected)
		c.enqueueRx(GroupWIFI, OpcodeWifiRespConStateChanged, st)

	case OpcodeWifiReqScan, OpcodeWifiReqPassiveScan:
		done := c.evScratch[:4]
		clear(done)
		done[0] = 2 // 2 APs found
		c.enqueueRx(GroupWIFI, OpcodeWifiRespScanDone, done)

	case OpcodeWifiReqScanResult:
		idx := c.txMem[hifHeaderOffset]
		res := c.evScratch[:44]
		clear(res)
		res[0] = idx
		if idx == 0 {
			res[1] = 256 - 45
			res[2] = byte(SecurityWPAPSK)
			res[3] = byte(Channel6)
			res[4], res[5], res[6], res[7], res[8], res[9] = 0xAA, 0xBB, 0xCC, 0x11, 0x22, 0x33
			copy(res[10:], "TestNet")
		} else {
			res[1] = 256 - 62
			res[2] = byte(SecurityOpen)
			res[3] = byte(Channel11)
			res[4], res[5], res[6], res[7], res[8], res[9] = 0xAA, 0xBB, 0xCC, 0x44, 0x55, 0x66
			copy(res[10:], "OpenGuest")
		}
		c.enqueueRx(GroupWIFI, OpcodeWifiRespScanResult, res)

	case OpcodeWifiReqCurrentRSSI:
		rssi := c.evScratch[:4]
		clear(rssi)
		rssi[0] = 256 - 47
		c.enqueueRx(GroupWIFI, OpcodeWifiRespCurrentRSSI, rssi)

	case OpcodeWifiReqGetConnInfo:
		info := c.evScratch[:48]
		clear(info)
		copy(info[0:33], "TestNet")
		info[33] = byte(SecurityWPAPSK)
		info[34], info[35], info[36], info[37] = 192, 168, 1, 42
		info[38], info[39], info[40], info[41], info[42], info[43] = 0xAA, 0xBB, 0xCC, 0x11, 0x22, 0x33
		info[44] = 256 - 47
		info[45] = byte(Channel6)
		c.enqueueRx(GroupWIFI, OpcodeWifiRespConnInfo, info)

	case OpcodeWifiReqGetSysTime:
		tm := c.evScratch[:8]
		clear(tm)
		binary.LittleEndian.PutUint16(tm[0:2], 2026)
		tm[2] = 11
		tm[3] = 30
		tm[4] = 22
		tm[5] = 15
		tm[6] = 30
		c.enqueueRx(GroupWIFI, OpcodeWifiRespGetSysTime, tm)
	}
}

// fakeSerial implements core/hal/uart.UART over static buffers for SerialBridge tests.
type fakeSerial struct {
	rx    [128]byte
	rxPos int
	rxLen int
	tx    [128]byte
	txLen int
}

func (s *fakeSerial) feed(b []byte) {
	s.rxPos = 0
	s.rxLen = copy(s.rx[:], b)
	s.txLen = 0
}

func (s *fakeSerial) Read(p []byte) (int, error) {
	if s.rxPos >= s.rxLen {
		return 0, nil
	}
	n := copy(p, s.rx[s.rxPos:s.rxLen])
	s.rxPos += n
	return n, nil
}

func (s *fakeSerial) Write(p []byte) (int, error) {
	n := copy(s.tx[s.txLen:], p)
	s.txLen += n
	return len(p), nil
}

func (s *fakeSerial) WriteString(str string) (int, error) {
	n := copy(s.tx[s.txLen:], str)
	s.txLen += n
	return len(str), nil
}

func (s *fakeSerial) Buffered() int               { return s.rxLen - s.rxPos }
func (s *fakeSerial) Flush() error                { return nil }
func (s *fakeSerial) SetBaudRate(hz uint32) error { return nil }

var (
	testRxPoolMem [4 * 512]byte
	testTxPoolMem [4 * 512]byte
	testChip      fakeWINCChip
	testIRQPin    fakePin
	testCSPin     fakePin
	testEnPin     fakePin
	testRstPin    fakePin
	testSerial    fakeSerial
	testDrv       Device[*fakeWINCChip, *fakePin, cache.NoCache]
	testBridge    SerialBridge[*fakeWINCChip, *fakePin, cache.NoCache, *fakeSerial]
)

func setupTestDriver(t *testing.T, withTxPool bool) (*pool.FixedPool[cache.NoCache], *pool.FixedPool[cache.NoCache]) {
	t.Helper()
	rxPool := pool.MustNewFixed[cache.NoCache](testRxPoolMem[:], 512, 32)
	var txPool *pool.FixedPool[cache.NoCache]
	if withTxPool {
		txPool = pool.MustNewFixed[cache.NoCache](testTxPoolMem[:], 512, 32)
	}

	testChip.reset(&testIRQPin)
	cfg := Config[*fakeWINCChip, *fakePin, cache.NoCache]{
		SPI:              &testChip,
		CS:               &testCSPin,
		IRQ:              &testIRQPin,
		Enable:           &testEnPin,
		Reset:            &testRstPin,
		DisableResetPins: true,
		Mode:             ModeEthernet,
		PacketSize:       1024,
		RxPool:           rxPool,
		TxPool:           txPool,
	}
	if err := testDrv.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if err := testDrv.Initialize(); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	return rxPool, txPool
}

func TestInitializeEthernetModeAndMAC(t *testing.T) {
	setupTestDriver(t, true)

	// Verify NetDevice interface satisfaction.
	var dev device.NetDevice = &testDrv
	_ = dev

	// Verify Ethernet bypass bit + PMU bit + reserved1 bit in NMI_GP_REG_1.
	wantGP1 := haveEthernetModeBit | haveUsePMUBit | haveReserved1Bit
	if testChip.gpReg1 != wantGP1 {
		t.Fatalf("gpReg1 = %#x, want %#x", testChip.gpReg1, wantGP1)
	}
	if testChip.crcEnabled {
		t.Fatal("expected SPI CRC to be disabled after initialization")
	}
	if testDrv.ChipID() != 0x1503A0 {
		t.Fatalf("ChipID = %#x, want 0x1503A0", testDrv.ChipID())
	}
	if got := testDrv.Firmware().String(); got != "19.7.7" {
		t.Fatalf("Firmware = %q, want 19.7.7", got)
	}

	mac, err := testDrv.MACAddress()
	if err != nil {
		t.Fatalf("MACAddress failed: %v", err)
	}
	if mac != ([6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}) {
		t.Fatalf("MACAddress = %x, want 02:11:22:33:44:55", mac)
	}

	otp, err := testDrv.OTPMACAddress()
	if err != nil {
		t.Fatalf("OTPMACAddress failed: %v", err)
	}
	if otp != ([6]byte{0xF8, 0xF0, 0x05, 0xAA, 0xBB, 0xCC}) {
		t.Fatalf("OTPMACAddress = %x, want f8:f0:05:aa:bb:cc", otp)
	}

	override := [6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE}
	if err = testDrv.SetMACAddress(override); err != nil {
		t.Fatalf("SetMACAddress failed: %v", err)
	}
	if got, _ := testDrv.MACAddress(); got != override {
		t.Fatalf("overridden MACAddress = %x, want %x", got, override)
	}

	// Unicast MAC must be rejected by EnableMulticast.
	if err = testDrv.EnableMulticast(override); err != ErrNotMulticast {
		t.Fatalf("EnableMulticast(unicast) = %v, want ErrNotMulticast", err)
	}
	mcast := [6]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0xFB}
	if err = testDrv.EnableMulticast(mcast); err != nil {
		t.Fatalf("EnableMulticast failed: %v", err)
	}
	if testChip.lastTxOpcode != OpcodeWifiReqSetMACMcast || testChip.txMem[hifHeaderOffset+6] != 1 {
		t.Fatalf("unexpected multicast add frame: op=%d add=%d", testChip.lastTxOpcode, testChip.txMem[hifHeaderOffset+6])
	}
	if err = testDrv.DisableMulticast(mcast); err != nil {
		t.Fatalf("DisableMulticast failed: %v", err)
	}
	if testChip.txMem[hifHeaderOffset+6] != 0 {
		t.Fatalf("expected multicast remove flag 0, got %d", testChip.txMem[hifHeaderOffset+6])
	}
}

func TestWifiWorkflowAndQueries(t *testing.T) {
	setupTestDriver(t, true)
	ctx := context.Background()

	results, err := testDrv.ScanNetworks(ctx, nil)
	if err != nil {
		t.Fatalf("ScanNetworks failed: %v", err)
	}
	if len(results) != 2 || results[0].SSID() != "TestNet" || results[1].SSID() != "OpenGuest" {
		t.Fatalf("unexpected scan results: %+v", results)
	}

	var linkStates []bool
	testDrv.SetLinkCallback(func(up bool) {
		linkStates = append(linkStates, up)
	})

	if err = testDrv.JoinWPA2(ctx, "TestNet", "supersecret"); err != nil {
		t.Fatalf("JoinWPA2 failed: %v", err)
	}
	if !testDrv.IsConnected() {
		t.Fatal("expected station to be connected")
	}

	// Enable automatic sleep mode and verify wake/sleep handshakes still allow RSSI/ConnInfo/SysTime.
	if err = testDrv.SetSleepMode(PowerSaveAutomatic, true); err != nil {
		t.Fatalf("SetSleepMode failed: %v", err)
	}

	rssi, err := testDrv.RSSI()
	if err != nil || rssi != -47 {
		t.Fatalf("RSSI = (%d, %v), want (-47, nil)", rssi, err)
	}

	info, err := testDrv.ConnectionInfo()
	if err != nil || info.SSID() != "TestNet" || info.Channel != Channel6 {
		t.Fatalf("ConnectionInfo = (%+v, %v)", info, err)
	}

	sysTm, err := testDrv.SystemTime()
	if err != nil || sysTm.Year != 2026 || sysTm.Month != 11 || sysTm.Day != 30 {
		t.Fatalf("SystemTime = (%+v, %v)", sysTm, err)
	}
	if got := sysTm.Time(); got.Year() != 2026 || got.Month() != time.November {
		t.Fatalf("SystemTime.Time() = %v", got)
	}

	if err = testDrv.EnableAP(APConfig{
		SSID:     "WINC-AP",
		Channel:  Channel6,
		Security: SecurityWPAPSK,
		WPAKey:   "apsecret123",
	}); err != nil {
		t.Fatalf("EnableAP failed: %v", err)
	}
	if testChip.lastTxOpcode != OpcodeWifiReqEnableAP || testChip.lastTxLen != hifHeaderOffset+148 {
		t.Fatalf("unexpected EnableAP HIF packet: op=%d len=%d", testChip.lastTxOpcode, testChip.lastTxLen)
	}
	if err = testDrv.DisableAP(); err != nil {
		t.Fatalf("DisableAP failed: %v", err)
	}

	if err = testDrv.Leave(); err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	if err = testDrv.Poll(); err != nil {
		t.Fatalf("Poll after Leave failed: %v", err)
	}
	if testDrv.IsConnected() {
		t.Fatal("expected station to be disconnected after Leave")
	}
	if len(linkStates) != 2 || !linkStates[0] || linkStates[1] {
		t.Fatalf("unexpected link transitions: %v", linkStates)
	}

	testChip.gpioIn = 1 << GPIO6
	if err = testDrv.SetGPIODirection(GPIO4, GPIOOutput); err != nil {
		t.Fatalf("SetGPIODirection failed: %v", err)
	}
	if err = testDrv.SetGPIO(GPIO4, true); err != nil {
		t.Fatalf("SetGPIO failed: %v", err)
	}
	if testChip.gpioOut&(1<<GPIO4) == 0 {
		t.Fatal("expected GPIO4 output bit set")
	}
	high, err := testDrv.GetGPIO(GPIO6)
	if err != nil || !high {
		t.Fatalf("GetGPIO(GPIO6) = (%v, %v), want (true, nil)", high, err)
	}
}

func TestEthernetPassthroughAndZeroAllocHotPaths(t *testing.T) {
	rxPool, txPool := setupTestDriver(t, true)
	ctx := context.Background()

	// Connect station first so RSSI hot-path check is also valid.
	if err := testDrv.JoinWPA2(ctx, "TestNet", "supersecret"); err != nil {
		t.Fatalf("JoinWPA2 failed: %v", err)
	}

	var rxCount int
	var rxLastLen int
	var rxLastEtherType uint16
	testDrv.SetRxCallback(func(frame device.RxFrame) {
		rxCount++
		rxLastLen = len(frame.Data)
		rxLastEtherType = binary.BigEndian.Uint16(frame.Data[12:14])
		// Verify idempotent Release on copies and zero-frame Release.
		dup := frame
		frame.Release()
		dup.Release()
		var zero device.RxFrame
		zero.Release()
	})

	var ethTx [60]byte
	ethTx[0], ethTx[1], ethTx[2], ethTx[3], ethTx[4], ethTx[5] = 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF
	ethTx[6], ethTx[7], ethTx[8], ethTx[9], ethTx[10], ethTx[11] = 0x02, 0x11, 0x22, 0x33, 0x44, 0x55
	ethTx[12], ethTx[13] = 0x08, 0x06 // ARP
	ethTx[14] = 0x42

	var ethRx [64]byte
	ethRx[0], ethRx[1], ethRx[2], ethRx[3], ethRx[4], ethRx[5] = 0x02, 0x11, 0x22, 0x33, 0x44, 0x55
	ethRx[6], ethRx[7], ethRx[8], ethRx[9], ethRx[10], ethRx[11] = 0xAA, 0xBB, 0xCC, 0x11, 0x22, 0x33
	ethRx[12], ethRx[13] = 0x08, 0x00 // IPv4
	ethRx[14] = 0x45

	var scanSeen int
	onScan := func(r *ScanResult) {
		if len(r.SSIDBytes()) > 0 {
			scanSeen++
		}
	}

	testChip.ethTxCount = 0

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	for i := 0; i < 20; i++ {
		// 1. Pooled Ethernet TX.
		if err := testDrv.SendEthernet(ethTx[:]); err != nil {
			t.Fatal(err)
		}

		// 2. Direct (unpooled) Ethernet TX.
		testDrv.txPool = nil
		if err := testDrv.SendEthernet(ethTx[:]); err != nil {
			t.Fatal(err)
		}
		testDrv.txPool = txPool

		// 3. Passthrough Ethernet RX with non-zero firmware packet offset (8).
		testChip.enqueueEthernetRx(ethRx[:], 8)
		if err := testDrv.Poll(); err != nil {
			t.Fatal(err)
		}

		// 4. Wi-Fi Scan + RSSI query on steady-state path.
		if err := testDrv.Scan(ctx, nil, onScan); err != nil {
			t.Fatal(err)
		}
		if _, err := testDrv.RSSI(); err != nil {
			t.Fatal(err)
		}
	}

	runtime.ReadMemStats(&after)

	if rxCount != 20 || rxLastLen != len(ethRx) || rxLastEtherType != 0x0800 {
		t.Fatalf("unexpected RX state: count=%d len=%d type=%#x", rxCount, rxLastLen, rxLastEtherType)
	}
	if testChip.ethTxCount != 40 || testChip.lastEthLen != len(ethTx) || testChip.lastEthFrame[14] != 0x42 {
		t.Fatalf("unexpected TX state: count=%d len=%d byte14=%#x", testChip.ethTxCount, testChip.lastEthLen, testChip.lastEthFrame[14])
	}
	if scanSeen != 40 {
		t.Fatalf("scanSeen = %d, want 40", scanSeen)
	}
	if rxPool.Stats().InUse != 0 || txPool.Stats().InUse != 0 {
		t.Fatalf("pool leak: rx=%+v tx=%+v", rxPool.Stats(), txPool.Stats())
	}
	if after.TotalAlloc != before.TotalAlloc {
		t.Fatalf("expected 0 heap bytes allocated on WINC passthrough TX/RX/Poll/Scan/RSSI hot paths, got %d bytes",
			after.TotalAlloc-before.TotalAlloc)
	}
}

func TestSerialBridgeZeroAlloc(t *testing.T) {
	testChip.reset(&testIRQPin)
	if err := testDrv.Configure(Config[*fakeWINCChip, *fakePin, cache.NoCache]{
		SPI:              &testChip,
		CS:               &testCSPin,
		IRQ:              &testIRQPin,
		Enable:           &testEnPin,
		Reset:            &testRstPin,
		DisableResetPins: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := testBridge.Init(&testSerial, &testDrv); err != nil {
		t.Fatalf("SerialBridge.Init failed: %v", err)
	}

	// Build a read-register command frame for regChipID (0x1000):
	// 0xA5 + 12-byte header (cmd=0, rsvd=0, size=0, addr=0x00001000, val=0) with XOR checksum byte in header[1].
	var readRegFrame [13]byte
	readRegFrame[0] = bridgeOpCommand
	readRegFrame[1] = bridgeCmdReadReg
	binary.BigEndian.PutUint32(readRegFrame[5:9], regChipID)
	var csum byte
	for i := 1; i < 13; i++ {
		csum ^= readRegFrame[i]
	}
	readRegFrame[2] = csum // byte[1] of the 12-byte header makes XOR == 0

	var handshake [1]byte
	handshake[0] = bridgeOpHandshake

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	for i := 0; i < 10; i++ {
		testSerial.feed(handshake[:])
		if err := testBridge.Process(); err != nil {
			t.Fatal(err)
		}
		if testSerial.txLen != 1 || testSerial.tx[0] != bridgeRespIDVarBr {
			t.Fatalf("handshake resp = %x", testSerial.tx[:testSerial.txLen])
		}

		testSerial.feed(readRegFrame[:])
		for step := 0; step < 3; step++ {
			if err := testBridge.Process(); err != nil {
				t.Fatal(err)
			}
		}
		if testSerial.txLen != 5 || testSerial.tx[0] != bridgeRespAck {
			t.Fatalf("readReg resp = %x", testSerial.tx[:testSerial.txLen])
		}
		gotReg := binary.BigEndian.Uint32(testSerial.tx[1:5])
		if gotReg != 0x1503A0 {
			t.Fatalf("bridge readChipID = %#x, want 0x1503A0", gotReg)
		}
	}

	runtime.ReadMemStats(&after)
	if after.TotalAlloc != before.TotalAlloc {
		t.Fatalf("expected 0 heap bytes allocated in SerialBridge.Process, got %d bytes",
			after.TotalAlloc-before.TotalAlloc)
	}
}
