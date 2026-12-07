package wifi

import (
	"cache"
	"encoding/binary"
	"sync"
	"time"
)

// CYW43439 shared-bus Bluetooth HCI transport constants (port of cybt_shared_bus).
// On boards such as the Raspberry Pi Pico W, Pico 2 W and RM2 modules (Pimoroni
// Plasma 2350 W), the CYW43439 Bluetooth core has no dedicated UART; H4 HCI
// packets travel through two 4 KiB circular buffers in shared backplane RAM.
const (
	btfwMemOffset     uint32 = 0x19000000
	bt2wlanPwrupAddr  uint32 = 0x00640894
	bt2wlanPwrupWake  uint32 = 0x03
	btCtrlRegAddr     uint32 = 0x18000C7C
	wlanRamBaseReg    uint32 = 0x18000D68
	hostCtrlRegAddr   uint32 = 0x18000D6C
	btsdioFwbufSize   uint32 = 0x1000
	btsdioOffsetH2B   uint32 = 0x0000
	btsdioOffsetB2H   uint32 = btsdioFwbufSize
	btsdioOffsetH2BIn uint32 = 0x2000

	btsdioRegDataValid uint32 = 1 << 1
	btsdioRegWakeBT    uint32 = 1 << 17
	btsdioRegSwRdy     uint32 = 1 << 24

	btsdioRegBTAwake uint32 = 1 << 8
	btsdioRegFwRdy   uint32 = 1 << 24

	btfwWaitMs      = 150
	btfwPollRetries = 300

	btfwAddrModeExtended = 1
	btfwAddrModeSegment  = 2
	btfwAddrModeLinear32 = 3

	btfwHexData            = 0
	btfwHexEndOfFile       = 1
	btfwHexExtendedSegment = 2
	btfwHexExtendedLinear  = 4
	btfwHexAbsolute32      = 5

	btMaxHCIPacket = 4 + 1024 + 8
)

// BluetoothBus is an io.ReadWriter that carries H4 HCI packets between the
// sibling cypress/cyw4343w/bluetooth driver and the CYW43439 Bluetooth core
// over the shared gSPI/SDIO backplane ring buffers.
//
// Pass a BluetoothBus as Config.Transport to bluetooth.New (with Config.Patch
// left nil, as OpenBluetooth / Init already loads the Bluetooth firmware into
// backplane RAM). Note that CYW43439 shared-bus Bluetooth requires the
// combined Wi-Fi + Bluetooth WLAN firmware image (wb43439A0).
type BluetoothBus[BusT Bus, CacheT cache.CacheOps] struct {
	c           *Cyw4343w[BusT, CacheT]
	mu          sync.Mutex
	initialized bool

	wlanRamBase uint32
	h2bBufAddr  uint32
	b2hBufAddr  uint32
	h2bInAddr   uint32
	h2bOutAddr  uint32
	b2hInAddr   uint32
	b2hOutAddr  uint32
	hostCtrlReg uint32

	// 4-byte-aligned staging buffers so neither Read nor Write allocates on the heap.
	txBuf    [btMaxHCIPacket]byte
	rxBuf    [btMaxHCIPacket]byte
	rxPos    int
	rxEnd    int
	fwBuf    [320]byte
	fwRecBuf [260]byte
	idxBuf   [16]byte
	hdrBuf   [4]byte
}

// OpenBluetooth downloads the CYW43439 Bluetooth firmware image over the
// shared backplane and initializes the host/controller HCI ring buffers. The
// WLAN bus must already be initialized via Cyw4343w.Initialize (using the
// wb43439A0 combined WLAN+BT firmware).
func (c *Cyw4343w[BusT, CacheT]) OpenBluetooth(firmware []byte) (*BluetoothBus[BusT, CacheT], error) {
	var b BluetoothBus[BusT, CacheT]
	if err := b.Init(c, firmware); err != nil {
		return nil, err
	}
	return &b, nil
}

// Init downloads firmware to the CYW43439 Bluetooth core and initializes b in
// place without heap allocation.
func (b *BluetoothBus[BusT, CacheT]) Init(c *Cyw4343w[BusT, CacheT], firmware []byte) error {
	if c == nil || len(firmware) < 4 {
		return ErrBadArgument
	}
	b.mu.Lock()
	err := b.initLocked(c, firmware)
	b.mu.Unlock()
	return err
}

func (b *BluetoothBus[BusT, CacheT]) initLocked(c *Cyw4343w[BusT, CacheT], firmware []byte) error {
	if !c.busIsUp {
		return ErrNotUp
	}

	b.c = c
	b.hostCtrlReg = 0
	b.rxPos = 0
	b.rxEnd = 0
	b.initialized = false

	// Download BT firmware records into 0x19000000+.
	c.mutex.Lock()
	err := b.downloadFirmwareLocked(firmware)
	c.mutex.Unlock()
	if err != nil {
		return err
	}

	// Allow the BT Cortex-M3 core to boot and wait for FW_RDY.
	time.Sleep(btfwWaitMs * time.Millisecond)
	ready := false
	for i := 0; i < btfwPollRetries; i++ {
		c.mutex.Lock()
		reg, rerr := b.readRegLocked(btCtrlRegAddr)
		c.mutex.Unlock()
		if rerr != nil {
			return rerr
		}
		if reg&btsdioRegFwRdy != 0 {
			ready = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !ready {
		return ErrTimeout
	}

	// Initialize shared ring buffer addresses and zero indices, then wake BT
	// and assert SW_RDY.
	c.mutex.Lock()
	err = b.initRingBuffersLocked()
	c.mutex.Unlock()
	if err != nil {
		return err
	}

	if err := b.wakeBTLocked(); err != nil {
		return err
	}

	c.mutex.Lock()
	b.hostCtrlReg |= btsdioRegSwRdy
	err = b.writeRegLocked(hostCtrlRegAddr, b.hostCtrlReg)
	if err == nil {
		err = b.toggleBTIntrLocked()
	}
	c.mutex.Unlock()
	if err != nil {
		return err
	}

	b.initialized = true
	return nil
}

// Write transmits a complete H4 HCI packet (1-byte packet type indicator
// followed by payload) to the CYW43439 Bluetooth core.
func (b *BluetoothBus[BusT, CacheT]) Write(p []byte) (int, error) {
	b.mu.Lock()
	n, err := b.writeLocked(p)
	b.mu.Unlock()
	return n, err
}

func (b *BluetoothBus[BusT, CacheT]) writeLocked(p []byte) (int, error) {
	if !b.initialized || b.c == nil {
		return 0, ErrNotUp
	}
	if len(p) == 0 {
		return 0, nil
	}
	cmdLen := len(p) - 1
	rawLen := 4 + cmdLen
	alignedLen := (rawLen + 3) & ^3
	if alignedLen > len(b.txBuf) {
		return 0, ErrBadArgument
	}

	// BTSDIO header: 24-bit little-endian payload length + 1-byte H4 packet type.
	b.txBuf[0] = byte(cmdLen)
	b.txBuf[1] = byte(cmdLen >> 8)
	b.txBuf[2] = byte(cmdLen >> 16)
	b.txBuf[3] = p[0]
	copy(b.txBuf[4:], p[1:])
	for i := rawLen; i < alignedLen; i++ {
		b.txBuf[i] = 0
	}

	if err := b.wakeBTLocked(); err != nil {
		return 0, err
	}

	deadline := time.Now().Add(defaultTimeout)
	for {
		b.c.mutex.Lock()
		h2bIn, h2bOut, _, _, err := b.readIndicesLocked()
		if err != nil {
			b.c.mutex.Unlock()
			return 0, err
		}
		space := (h2bOut - (h2bIn + 4)) & (btsdioFwbufSize - 1)
		if uint32(alignedLen) <= space {
			err = b.writeH2BCircularLocked(h2bIn, b.txBuf[:alignedLen])
			b.c.mutex.Unlock()
			if err != nil {
				return 0, err
			}
			return len(p), nil
		}
		b.c.mutex.Unlock()

		if time.Now().After(deadline) {
			return 0, ErrTimeout
		}
		time.Sleep(time.Millisecond)
	}
}

// Read returns buffered H4 HCI bytes from the CYW43439 Bluetooth core, or
// (0, nil) immediately when no packet is pending.
func (b *BluetoothBus[BusT, CacheT]) Read(p []byte) (int, error) {
	b.mu.Lock()
	n, err := b.readLocked(p)
	b.mu.Unlock()
	return n, err
}

func (b *BluetoothBus[BusT, CacheT]) readLocked(p []byte) (int, error) {
	if !b.initialized || b.c == nil {
		return 0, ErrNotUp
	}
	if len(p) == 0 {
		return 0, nil
	}

	if b.rxPos < b.rxEnd {
		n := copy(p, b.rxBuf[b.rxPos:b.rxEnd])
		b.rxPos += n
		return n, nil
	}

	if err := b.pollOnePacketLocked(); err != nil {
		return 0, err
	}
	if b.rxPos < b.rxEnd {
		n := copy(p, b.rxBuf[b.rxPos:b.rxEnd])
		b.rxPos += n
		return n, nil
	}
	return 0, nil
}

func (b *BluetoothBus[BusT, CacheT]) pollOnePacketLocked() error {
	for {
		b.c.mutex.Lock()
		if err := b.c.busWake(); err != nil {
			b.c.mutex.Unlock()
			return err
		}
		// Ensure BT is awake before inspecting shared RAM indices.
		if b.hostCtrlReg&btsdioRegWakeBT == 0 {
			b.hostCtrlReg |= btsdioRegWakeBT
			if err := b.writeRegLocked(hostCtrlRegAddr, b.hostCtrlReg); err != nil {
				b.c.mutex.Unlock()
				return err
			}
		}
		reg, err := b.readRegLocked(btCtrlRegAddr)
		if err != nil {
			b.c.mutex.Unlock()
			return err
		}
		if reg&btsdioRegBTAwake == 0 {
			b.c.mutex.Unlock()
			if err := b.wakeBTLocked(); err != nil {
				return err
			}
			b.c.mutex.Lock()
		}

		_, _, b2hIn, b2hOut, err := b.readIndicesLocked()
		if err != nil {
			b.c.mutex.Unlock()
			return err
		}
		avail := (b2hIn - b2hOut) & (btsdioFwbufSize - 1)
		if avail < 4 {
			b.c.mutex.Unlock()
			return nil
		}

		// Read 4-byte BTSDIO packet header.
		if err := b.readB2HCircularLocked(b2hOut, b.hdrBuf[:]); err != nil {
			b.c.mutex.Unlock()
			return err
		}
		b2hOut = (b2hOut + 4) & (btsdioFwbufSize - 1)
		if err := b.writeRegLocked(b.b2hOutAddr, b2hOut); err != nil {
			b.c.mutex.Unlock()
			return err
		}
		if err := b.toggleBTIntrLocked(); err != nil {
			b.c.mutex.Unlock()
			return err
		}

		hciLen := int(b.hdrBuf[0]) | int(b.hdrBuf[1])<<8 | int(b.hdrBuf[2])<<16
		pktType := b.hdrBuf[3]
		alignedLen := (hciLen + 3) & ^3
		b.c.mutex.Unlock()

		if alignedLen == 0 {
			if pktType == 0 {
				continue
			}
			b.rxBuf[0] = pktType
			b.rxPos = 0
			b.rxEnd = 1
			return nil
		}
		if 1+alignedLen > len(b.rxBuf) {
			return errInvalidCommand
		}

		// Wait until the full aligned payload is present in the B2H ring.
		deadline := time.Now().Add(defaultTimeout)
		for {
			b.c.mutex.Lock()
			_, _, b2hIn, b2hOut, err = b.readIndicesLocked()
			if err != nil {
				b.c.mutex.Unlock()
				return err
			}
			avail = (b2hIn - b2hOut) & (btsdioFwbufSize - 1)
			if avail >= uint32(alignedLen) {
				err = b.readB2HCircularLocked(b2hOut, b.rxBuf[1:1+alignedLen])
				if err == nil {
					b2hOut = (b2hOut + uint32(alignedLen)) & (btsdioFwbufSize - 1)
					err = b.writeRegLocked(b.b2hOutAddr, b2hOut)
				}
				if err == nil {
					err = b.toggleBTIntrLocked()
				}
				b.c.mutex.Unlock()
				if err != nil {
					return err
				}
				break
			}
			b.c.mutex.Unlock()
			if time.Now().After(deadline) {
				return ErrTimeout
			}
			time.Sleep(time.Millisecond)
		}

		if pktType == 0 {
			continue
		}
		b.rxBuf[0] = pktType
		b.rxPos = 0
		b.rxEnd = 1 + hciLen
		return nil
	}
}

func (b *BluetoothBus[BusT, CacheT]) wakeBTLocked() error {
	b.c.mutex.Lock()
	if b.hostCtrlReg&btsdioRegWakeBT == 0 {
		b.hostCtrlReg |= btsdioRegWakeBT
		if err := b.writeRegLocked(hostCtrlRegAddr, b.hostCtrlReg); err != nil {
			b.c.mutex.Unlock()
			return err
		}
	}
	b.c.mutex.Unlock()

	for i := 0; i < btfwPollRetries; i++ {
		b.c.mutex.Lock()
		reg, err := b.readRegLocked(btCtrlRegAddr)
		b.c.mutex.Unlock()
		if err != nil {
			return err
		}
		if reg&btsdioRegBTAwake != 0 {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return ErrTimeout
}

func (b *BluetoothBus[BusT, CacheT]) initRingBuffersLocked() error {
	base, err := b.readRegLocked(wlanRamBaseReg)
	if err != nil {
		return err
	}
	b.wlanRamBase = base
	b.h2bBufAddr = base + btsdioOffsetH2B
	b.b2hBufAddr = base + btsdioOffsetB2H
	b.h2bInAddr = base + btsdioOffsetH2BIn
	b.h2bOutAddr = base + btsdioOffsetH2BIn + 4
	b.b2hInAddr = base + btsdioOffsetH2BIn + 8
	b.b2hOutAddr = base + btsdioOffsetH2BIn + 12

	if err := b.writeRegLocked(b.h2bInAddr, 0); err != nil {
		return err
	}
	if err := b.writeRegLocked(b.h2bOutAddr, 0); err != nil {
		return err
	}
	if err := b.writeRegLocked(b.b2hInAddr, 0); err != nil {
		return err
	}
	return b.writeRegLocked(b.b2hOutAddr, 0)
}

func (b *BluetoothBus[BusT, CacheT]) readIndicesLocked() (h2bIn, h2bOut, b2hIn, b2hOut uint32, err error) {
	if err = b.readMemLocked(b.h2bInAddr, b.idxBuf[:]); err != nil {
		return 0, 0, 0, 0, err
	}
	h2bIn = binary.LittleEndian.Uint32(b.idxBuf[0:4])
	h2bOut = binary.LittleEndian.Uint32(b.idxBuf[4:8])
	b2hIn = binary.LittleEndian.Uint32(b.idxBuf[8:12])
	b2hOut = binary.LittleEndian.Uint32(b.idxBuf[12:16])
	if h2bIn >= btsdioFwbufSize || h2bOut >= btsdioFwbufSize || b2hIn >= btsdioFwbufSize || b2hOut >= btsdioFwbufSize {
		return 0, 0, 0, 0, errInvalidCommand
	}
	return h2bIn, h2bOut, b2hIn, b2hOut, nil
}

func (b *BluetoothBus[BusT, CacheT]) writeH2BCircularLocked(h2bIn uint32, data []byte) error {
	n := uint32(len(data))
	if h2bIn+n <= btsdioFwbufSize {
		if err := b.writeMemLocked(b.h2bBufAddr+h2bIn, data); err != nil {
			return err
		}
	} else {
		first := btsdioFwbufSize - h2bIn
		if first >= 4 {
			if err := b.writeMemLocked(b.h2bBufAddr+h2bIn, data[:first]); err != nil {
				return err
			}
		} else {
			first = 0
		}
		if second := n - first; second > 0 {
			if err := b.writeMemLocked(b.h2bBufAddr, data[first:]); err != nil {
				return err
			}
		}
	}
	newIn := (h2bIn + n) & (btsdioFwbufSize - 1)
	if err := b.writeRegLocked(b.h2bInAddr, newIn); err != nil {
		return err
	}
	return b.toggleBTIntrLocked()
}

func (b *BluetoothBus[BusT, CacheT]) readB2HCircularLocked(b2hOut uint32, dst []byte) error {
	n := uint32(len(dst))
	if b2hOut+n <= btsdioFwbufSize {
		return b.readMemLocked(b.b2hBufAddr+b2hOut, dst)
	}
	first := btsdioFwbufSize - b2hOut
	if first >= 4 {
		if err := b.readMemLocked(b.b2hBufAddr+b2hOut, dst[:first]); err != nil {
			return err
		}
	} else {
		first = 0
	}
	if second := n - first; second > 0 {
		return b.readMemLocked(b.b2hBufAddr, dst[first:])
	}
	return nil
}

func (b *BluetoothBus[BusT, CacheT]) toggleBTIntrLocked() error {
	b.hostCtrlReg ^= btsdioRegDataValid
	return b.writeRegLocked(hostCtrlRegAddr, b.hostCtrlReg)
}

func (b *BluetoothBus[BusT, CacheT]) writeRegLocked(addr, val uint32) error {
	if err := b.c.busWake(); err != nil {
		return err
	}
	if err := b.c.writeBackplaneValue(addr, 4, val); err != nil {
		return err
	}
	return b.c.setBackplaneWindow(chipcommonBaseAddress)
}

func (b *BluetoothBus[BusT, CacheT]) readRegLocked(addr uint32) (uint32, error) {
	if err := b.c.busWake(); err != nil {
		return 0, err
	}
	v, err := b.c.readBackplaneValue(addr, 4)
	if err != nil {
		return 0, err
	}
	if err := b.c.setBackplaneWindow(chipcommonBaseAddress); err != nil {
		return 0, err
	}
	return v, nil
}

func (b *BluetoothBus[BusT, CacheT]) writeMemLocked(addr uint32, data []byte) error {
	if err := b.c.busWake(); err != nil {
		return err
	}
	for len(data) > 0 {
		n := min(len(data), blockSize)
		if pageRem := int(0x1000 - (addr & 0xFFF)); n > pageRem {
			n = pageRem
		}
		if err := b.c.setBackplaneWindow(addr); err != nil {
			return err
		}
		if err := b.c.bus.writeBytes(backplaneFunction, (addr&backplaneAddressMask)|sbAccess24BFlag, data[:n]); err != nil {
			return err
		}
		addr += uint32(n)
		data = data[n:]
	}
	return b.c.setBackplaneWindow(chipcommonBaseAddress)
}

func (b *BluetoothBus[BusT, CacheT]) readMemLocked(addr uint32, data []byte) error {
	if err := b.c.busWake(); err != nil {
		return err
	}
	for len(data) > 0 {
		n := min(len(data), blockSize)
		if pageRem := int(0x1000 - (addr & 0xFFF)); n > pageRem {
			n = pageRem
		}
		if err := b.c.setBackplaneWindow(addr); err != nil {
			return err
		}
		if err := b.c.bus.readBytes(backplaneFunction, (addr&backplaneAddressMask)|sbAccess24BFlag, data[:n]); err != nil {
			return err
		}
		addr += uint32(n)
		data = data[n:]
	}
	return b.c.setBackplaneWindow(chipcommonBaseAddress)
}

func (b *BluetoothBus[BusT, CacheT]) downloadFirmwareLocked(fw []byte) error {
	// Skip the length-prefixed NUL-terminated version string + record count byte
	// in compact binary cyw43_btfw images.
	verLen := int(fw[0])
	if verLen == 0 || verLen+2 > len(fw) || fw[verLen] != 0 {
		return errInvalidFirmwareImage
	}
	pos := verLen + 2

	if err := b.writeRegLocked(btfwMemOffset+bt2wlanPwrupAddr, bt2wlanPwrupWake); err != nil {
		return err
	}

	addrMode := btfwAddrModeExtended
	var hiAddr uint16
	var absBase32 uint32

	for pos < len(fw) {
		if pos+4 > len(fw) {
			return errInvalidFirmwareImage
		}
		numBytes := int(fw[pos])
		addr := uint16(fw[pos+1])<<8 | uint16(fw[pos+2])
		recType := fw[pos+3]
		pos += 4

		if numBytes == 0 {
			break
		}
		if pos+numBytes > len(fw) || numBytes > len(b.fwRecBuf) {
			return errInvalidFirmwareImage
		}
		rec := b.fwRecBuf[:numBytes]
		copy(rec, fw[pos:pos+numBytes])
		pos += numBytes

		switch recType {
		case btfwHexExtendedLinear:
			if numBytes < 2 {
				return errInvalidFirmwareImage
			}
			hiAddr = uint16(rec[0])<<8 | uint16(rec[1])
			addrMode = btfwAddrModeExtended
		case btfwHexExtendedSegment:
			if numBytes < 2 {
				return errInvalidFirmwareImage
			}
			hiAddr = uint16(rec[0])<<8 | uint16(rec[1])
			addrMode = btfwAddrModeSegment
		case btfwHexAbsolute32:
			if numBytes < 4 {
				return errInvalidFirmwareImage
			}
			absBase32 = binary.BigEndian.Uint32(rec[:4])
			addrMode = btfwAddrModeLinear32
		case btfwHexData:
			destAddr := uint32(addr)
			switch addrMode {
			case btfwAddrModeExtended:
				destAddr += uint32(hiAddr) << 16
			case btfwAddrModeSegment:
				destAddr += uint32(hiAddr) << 4
			case btfwAddrModeLinear32:
				destAddr += absBase32
			}
			if err := b.writeAlignedBTFWRecordLocked(btfwMemOffset+destAddr, rec); err != nil {
				return err
			}
		case btfwHexEndOfFile:
			return nil
		}
	}
	return nil
}

func (b *BluetoothBus[BusT, CacheT]) writeAlignedBTFWRecordLocked(startAddr uint32, rec []byte) error {
	writeLen := 0
	if pad := int(startAddr & 3); pad != 0 {
		startAddr &^= 3
		if err := b.readMemLocked(startAddr, b.hdrBuf[:]); err != nil {
			return err
		}
		for i := 0; i < pad; i++ {
			b.fwBuf[writeLen] = b.hdrBuf[i]
			writeLen++
		}
	}

	copy(b.fwBuf[writeLen:], rec)
	writeLen += len(rec)

	endAddr := startAddr + uint32(writeLen)
	if tail := int(endAddr & 3); tail != 0 {
		if err := b.readMemLocked(endAddr&^3, b.hdrBuf[:]); err != nil {
			return err
		}
		for i := tail; i < 4; i++ {
			b.fwBuf[writeLen] = b.hdrBuf[i]
			writeLen++
		}
	}

	return b.writeMemLocked(startAddr, b.fwBuf[:writeLen])
}
