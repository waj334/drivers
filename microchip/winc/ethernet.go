package winc

import (
	"cache"
	"encoding/binary"
	"net/device"
	"unsafe"

	"pkg.si-go.dev/chip/core/hal"
	"pkg.si-go.dev/chip/core/hal/pin"
)

// verifyNetDevice asserts at compile time that *Device satisfies device.NetDevice.
func verifyNetDevice[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps](d *Device[SPIT, PinT, CacheT]) device.NetDevice {
	return d
}

// SetRxCallback registers the callback invoked when an Ethernet frame arrives
// in passthrough mode. The frame must be released via frame.Release once
// consumed. The callback runs on the polling goroutine without driver locks held.
func (d *Device[SPIT, PinT, CacheT]) SetRxCallback(fn func(frame device.RxFrame)) {
	d.hifMutex.Lock()
	d.rxCallback = fn
	d.hifMutex.Unlock()
}

// SendEthernet transmits a raw 802.3 Ethernet frame (dest MAC | src MAC |
// ethertype | payload) over the WINC in passthrough mode.
func (d *Device[SPIT, PinT, CacheT]) SendEthernet(frame []byte) error {
	if len(frame) < EthernetHeaderLength {
		return hal.ErrInvalidBuffer
	}
	if len(frame) > MaxEthernetFrameSize {
		return ErrMessageTooLong
	}

	if d.mode != ModeEthernet {
		return ErrNotEthernetMode
	}

	if d.debug {
		debugLogEthFrame("TX", frame)
	}

	if d.txPool != nil {
		return d.sendEthernetPooled(frame)
	}
	return d.sendEthernetDirect(frame)
}

func (d *Device[SPIT, PinT, CacheT]) sendEthernetPooled(frame []byte) error {
	totalLen := uint16(ethernetHeaderOffset + len(frame))
	if uintptr(totalLen) > d.txPool.SlotSize() {
		return hal.ErrInvalidBuffer
	}

	slot := d.txPool.Get()
	if slot == nil {
		return ErrPoolExhausted
	}
	pkt := slot[:totalLen]

	// Stage HIF header + tstrM2MWifiTxPacketInfo + 22-byte WLAN header headroom
	// + Ethernet frame before taking the HIF mutex so the critical section only
	// covers the bus transfer.
	pkt[0] = byte(GroupWIFI)
	pkt[1] = byte(OpcodeWifiReqSendEthernetPacket)
	binary.LittleEndian.PutUint16(pkt[2:4], totalLen)
	pkt[4] = 0
	pkt[5] = 0
	pkt[6] = 0
	pkt[7] = 0
	binary.LittleEndian.PutUint16(pkt[8:10], uint16(len(frame)))
	binary.LittleEndian.PutUint16(pkt[10:12], EthernetHeaderLength)
	clear(pkt[12:ethernetHeaderOffset])
	copy(pkt[ethernetHeaderOffset:], frame)

	d.txPool.PrepareTx(pkt)

	d.hifMutex.Lock()
	if !d.initialized {
		d.hifMutex.Unlock()
		d.txPool.Put(slot)
		return ErrNotInitialized
	}

	dmaAddr, err := d.hifAllocateTxLocked(GroupWIFI, OpcodeWifiReqSendEthernetPacket|opcodeReqDataPkt, totalLen)
	if err != nil {
		d.hifMutex.Unlock()
		d.txPool.Put(slot)
		return err
	}

	if err = d.writeBlock(dmaAddr, pkt); err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		d.txPool.Put(slot)
		return err
	}

	err = d.hifCommitTxLocked(dmaAddr)
	d.hifMutex.Unlock()
	d.txPool.Put(slot)
	return err
}

func (d *Device[SPIT, PinT, CacheT]) sendEthernetDirect(frame []byte) error {
	totalLen := uint16(ethernetHeaderOffset + len(frame))

	d.hifMutex.Lock()
	if !d.initialized {
		d.hifMutex.Unlock()
		return ErrNotInitialized
	}

	dmaAddr, err := d.hifAllocateTxLocked(GroupWIFI, OpcodeWifiReqSendEthernetPacket|opcodeReqDataPkt, totalLen)
	if err != nil {
		d.hifMutex.Unlock()
		return err
	}

	// Write HIF header (8 bytes) + tstrM2MWifiTxPacketInfo (4 bytes) together.
	hdr := d.hifHdrBuf[:12]
	hdr[0] = byte(GroupWIFI)
	hdr[1] = byte(OpcodeWifiReqSendEthernetPacket)
	binary.LittleEndian.PutUint16(hdr[2:4], totalLen)
	hdr[4] = 0
	hdr[5] = 0
	hdr[6] = 0
	hdr[7] = 0
	binary.LittleEndian.PutUint16(hdr[8:10], uint16(len(frame)))
	binary.LittleEndian.PutUint16(hdr[10:12], EthernetHeaderLength)

	if err = d.writeBlock(dmaAddr, hdr); err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return err
	}
	if err = d.writeBlock(dmaAddr+ethernetHeaderOffset, frame); err != nil {
		d.chipSleepCancelLocked()
		d.hifMutex.Unlock()
		return err
	}

	err = d.hifCommitTxLocked(dmaAddr)
	d.hifMutex.Unlock()
	return err
}

func (d *Device[SPIT, PinT, CacheT]) handleEthernetRxLocked(addr uint32) error {
	// tstrM2mIpRsvdPkt: u16PktSz (2), u16PktOffset (2).
	rsvd := d.rxScratch[:4]
	if err := d.hifReceiveLocked(addr, rsvd, false); err != nil {
		return err
	}

	pktSz := binary.LittleEndian.Uint16(rsvd[0:2])
	pktOffset := binary.LittleEndian.Uint16(rsvd[2:4])

	if pktSz < EthernetHeaderLength || d.rxCallback == nil || d.rxPool == nil || uintptr(pktSz) > d.rxPool.SlotSize() {
		return d.setRxDoneLocked()
	}

	frameAddr := addr + uint32(pktOffset)
	if frameAddr < d.rxAddr || (frameAddr+uint32(pktSz)) > (d.rxAddr+d.rxSize) {
		return d.setRxDoneLocked()
	}

	slot := d.rxPool.Get()
	if slot == nil {
		if d.debug {
			debugLogU32("[WINC] dropped rx frame len=", uint32(pktSz), " (pool exhausted)\n")
		}
		return d.setRxDoneLocked()
	}

	buf := slot[:pktSz]
	d.rxPool.CompleteRx(buf)
	if err := d.hifReceiveLocked(frameAddr, buf, true); err != nil {
		d.rxPool.Put(slot)
		return err
	}
	d.rxPool.CompleteRx(buf)

	if d.debug {
		debugLogEthFrame("RX", buf)
	}

	slotPtr := unsafe.Pointer(&slot[0])
	idx := d.rxPool.SlotIndex(slotPtr)
	var gen uint32
	if idx < uintptr(len(d.rxSlotGen)) {
		gen = d.rxSlotGen[idx].Add(1)
	}

	d.pollCb.hasRx = true
	d.pollCb.rxCb = d.rxCallback
	d.pollCb.rxFrame = device.RxFrame{
		Data:         buf,
		ReleaseFn:    releaseRxSlot[SPIT, PinT, CacheT],
		ReleaseOwner: unsafe.Pointer(d),
		ReleaseSlot:  slotPtr,
		ReleaseGen:   gen,
	}
	return nil
}

func releaseRxSlot[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps](owner, slot unsafe.Pointer, gen uint32) {
	d := (*Device[SPIT, PinT, CacheT])(owner)
	idx := d.rxPool.SlotIndex(slot)
	if idx < uintptr(len(d.rxSlotGen)) {
		if !d.rxSlotGen[idx].CompareAndSwap(gen, gen+1) {
			return
		}
	}
	d.rxPool.PutSlot(slot)
}

// MACAddress returns the 6-byte working hardware MAC address of the WINC.
func (d *Device[SPIT, PinT, CacheT]) MACAddress() ([6]byte, error) {
	var mac [6]byte
	d.hifMutex.Lock()
	if !d.initialized {
		d.hifMutex.Unlock()
		return mac, ErrNotInitialized
	}
	if d.macValid {
		mac = d.mac
		d.hifMutex.Unlock()
		return mac, nil
	}

	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return mac, err
	}
	mac, err := d.readMACAddressLocked()
	if err == nil {
		d.mac = mac
		d.macValid = true
	}
	_ = d.chipSleepLocked()
	d.hifMutex.Unlock()
	return mac, err
}

func (d *Device[SPIT, PinT, CacheT]) readMACAddressLocked() ([6]byte, error) {
	var mac [6]byte
	regVal, err := d.readMacEfuseMibLocked()
	if err != nil {
		return mac, err
	}
	addr := (regVal & 0xFFFF) | ahbDataMemBase
	buf := d.rxScratch[:6]
	if err = d.readBlock(addr, buf); err != nil {
		return mac, err
	}
	for i := 0; i < 6; i++ {
		mac[i] = buf[i]
	}
	return mac, nil
}

// OTPMACAddress reads the factory MAC address programmed in OTP/eFuse memory.
func (d *Device[SPIT, PinT, CacheT]) OTPMACAddress() ([6]byte, error) {
	var mac [6]byte
	d.hifMutex.Lock()
	if !d.initialized {
		d.hifMutex.Unlock()
		return mac, ErrNotInitialized
	}
	if err := d.chipWakeLocked(); err != nil {
		d.hifMutex.Unlock()
		return mac, err
	}
	regVal, err := d.readMacEfuseMibLocked()
	if err == nil {
		if regVal&0xFFFF0000 == 0 {
			err = ErrNoOTPMAC
		} else {
			addr := (regVal >> 16) | ahbDataMemBase
			buf := d.rxScratch[:6]
			if err = d.readBlock(addr, buf); err == nil {
				for i := 0; i < 6; i++ {
					mac[i] = buf[i]
				}
			}
		}
	}
	_ = d.chipSleepLocked()
	d.hifMutex.Unlock()
	return mac, err
}

func (d *Device[SPIT, PinT, CacheT]) readMacEfuseMibLocked() (uint32, error) {
	gp2, err := d.readRegister(regGPReg2)
	if err != nil {
		return 0, err
	}
	if gp2 != 0 {
		gpBuf := d.rxScratch[:8]
		if err = d.readBlock(gp2|ahbDataMemBase, gpBuf); err != nil {
			return 0, err
		}
		return binary.LittleEndian.Uint32(gpBuf[0:4]), nil
	}
	return d.readRegister(regGPReg0)
}

// SetMACAddress overrides the working MAC address in WINC configuration RAM.
// Call after Initialize and before joining a network or starting Soft-AP.
func (d *Device[SPIT, PinT, CacheT]) SetMACAddress(mac [6]byte) error {
	// tstrM2mSetMacAddress: au8Mac[6], pad[2] (8 bytes).
	d.ctrlMutex.Lock()
	payload := d.ctrlBuf[:8]
	clear(payload)
	for i := 0; i < 6; i++ {
		payload[i] = mac[i]
	}
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetMACAddress, payload, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		return err
	}
	d.hifMutex.Lock()
	d.mac = mac
	d.macValid = true
	d.hifMutex.Unlock()
	return nil
}

// EnableMulticast adds a multicast MAC address to the WINC receive filter in
// Ethernet passthrough mode.
func (d *Device[SPIT, PinT, CacheT]) EnableMulticast(mac [6]byte) error {
	return d.setMulticastFilter(mac, true)
}

// DisableMulticast removes a multicast MAC address from the WINC receive filter.
func (d *Device[SPIT, PinT, CacheT]) DisableMulticast(mac [6]byte) error {
	return d.setMulticastFilter(mac, false)
}

func (d *Device[SPIT, PinT, CacheT]) setMulticastFilter(mac [6]byte, enable bool) error {
	if mac[0]&0x01 == 0 {
		return ErrNotMulticast
	}
	if d.mode != ModeEthernet {
		return ErrNotEthernetMode
	}
	// tstrM2MMulticastMac: au8macaddress[6], u8AddRemove(1), pad(1).
	d.ctrlMutex.Lock()
	payload := d.ctrlBuf[:8]
	clear(payload)
	for i := 0; i < 6; i++ {
		payload[i] = mac[i]
	}
	if enable {
		payload[6] = 1
	}
	err := d.hifSend(GroupWIFI, OpcodeWifiReqSetMACMcast, payload, nil, 0)
	d.ctrlMutex.Unlock()
	return err
}
