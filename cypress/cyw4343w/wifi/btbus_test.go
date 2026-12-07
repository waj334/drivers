package wifi

import (
	"bytes"
	"cache"
	"encoding/binary"
	"pool"
	"runtime"
	"testing"
)

// fakeBTSPIHost simulates CYW43439 F0/F1 backplane registers + shared RAM for
// BluetoothBus firmware download and circular H2B/B2H HCI transfers.
type fakeBTSPIHost struct {
	bpWindow uint32
	btCtrl   uint32
	hostCtrl uint32
	btPwr    uint32
	btRam    [64]byte
	shared   [0x2010]byte // 4 KiB H2B + 4 KiB B2H + 16-byte indices
}

const fakeWlanRamBase = 0x18040000

func (h *fakeBTSPIHost) resolveAddr(cmd uint32) uint32 {
	off := (cmd >> 11) & backplaneAddressMask
	return h.bpWindow | off
}

func (h *fakeBTSPIHost) Write(cmd uint32, data []byte) error {
	fn := busFunctionType((cmd >> 28) & 3)
	rawOff := (cmd >> 11) & 0x1FFFF
	n := int(cmd & 0x7FF)
	if n == 0 {
		n = spiMaxTransfer
	}
	if fn != backplaneFunction {
		return nil
	}
	switch rawOff {
	case sdioBackplaneAddressLow:
		h.bpWindow = (h.bpWindow &^ 0x0000FF00) | (uint32(data[0]) << 8)
		return nil
	case sdioBackplaneAddressMid:
		h.bpWindow = (h.bpWindow &^ 0x00FF0000) | (uint32(data[0]) << 16)
		return nil
	case sdioBackplaneAddressHigh:
		h.bpWindow = (h.bpWindow &^ 0xFF000000) | (uint32(data[0]) << 24)
		return nil
	case sdioSleepCsr, sdioChipClockCsr:
		return nil
	}

	addr := h.resolveAddr(cmd)
	switch {
	case addr == btfwMemOffset+bt2wlanPwrupAddr && n == 4:
		h.btPwr = binary.LittleEndian.Uint32(data[:4])
	case addr == hostCtrlRegAddr && n == 4:
		h.hostCtrl = binary.LittleEndian.Uint32(data[:4])
		if h.hostCtrl&btsdioRegWakeBT != 0 {
			h.btCtrl |= btsdioRegBTAwake
		}
	case addr >= btfwMemOffset && int(addr-btfwMemOffset)+n <= len(h.btRam):
		off := int(addr - btfwMemOffset)
		copy(h.btRam[off:off+n], data[:n])
		h.btCtrl |= btsdioRegFwRdy
	case addr >= fakeWlanRamBase && int(addr-fakeWlanRamBase)+n <= len(h.shared):
		off := int(addr - fakeWlanRamBase)
		copy(h.shared[off:off+n], data[:n])
	}
	return nil
}

func (h *fakeBTSPIHost) Read(cmd uint32, data []byte) error {
	fn := busFunctionType((cmd >> 28) & 3)
	rawOff := (cmd >> 11) & 0x1FFFF
	n := int(cmd & 0x7FF)
	if n == 0 {
		n = spiMaxTransfer
	}
	clear(data)
	if fn != backplaneFunction || len(data) < spiResponseDelay+n {
		return nil
	}
	out := data[spiResponseDelay : spiResponseDelay+n]
	if rawOff == sdioSleepCsr {
		out[0] = byte(sbsdioSlpcsrKeepWlKso | sbsdioSlpcsrWlDevon)
		return nil
	}

	addr := h.resolveAddr(cmd)
	switch {
	case addr == btCtrlRegAddr && n == 4:
		binary.LittleEndian.PutUint32(out, h.btCtrl)
	case addr == wlanRamBaseReg && n == 4:
		binary.LittleEndian.PutUint32(out, fakeWlanRamBase)
	case addr >= btfwMemOffset && int(addr-btfwMemOffset)+n <= len(h.btRam):
		off := int(addr - btfwMemOffset)
		copy(out, h.btRam[off:off+n])
	case addr >= fakeWlanRamBase && int(addr-fakeWlanRamBase)+n <= len(h.shared):
		off := int(addr - fakeWlanRamBase)
		copy(out, h.shared[off:off+n])
	}
	return nil
}

var (
	btTestHost fakeBTSPIHost
	btTestDrv  Cyw4343w[*SPIBus[*fakeBTSPIHost], cache.NoCache]
	btTestBus  BluetoothBus[*SPIBus[*fakeBTSPIHost], cache.NoCache]
)

func TestBluetoothBusWrapAndZeroAlloc(t *testing.T) {
	txPool := pool.MustNewFixed[cache.NoCache](testTxMem[:], 256, 32)
	rxPool := pool.MustNewFixed[cache.NoCache](testRxMem[:], 256, 32)
	ctrlPool := pool.MustNewFixed[cache.NoCache](testCtrlMem[:], 256, 32)

	host := &btTestHost
	*host = fakeBTSPIHost{}
	drv := &btTestDrv
	bus := NewSPIBus(host)
	bus.word32 = true
	var dummyImg [4]byte
	if err := drv.Configure(Config[*SPIBus[*fakeBTSPIHost], cache.NoCache]{
		Bus:         bus,
		Firmware:    dummyImg[:],
		Nvram:       dummyImg[:],
		Clm:         dummyImg[:],
		TxPool:      txPool,
		RxPool:      rxPool,
		ControlPool: ctrlPool,
	}); err != nil {
		t.Fatal(err)
	}
	drv.chipId = 43439
	drv.busIsUp = true

	// Build a minimal binary cyw43_btfw image with an unaligned 5-byte DATA record at 0x0001.
	btfw := []byte{
		0x05, 'T', 'E', 'S', 'T', 0x00, // version string ("TEST\0", len=5)
		0x02,                           // record count
		0x02, 0x00, 0x00, btfwHexExtendedLinear, 0x00, 0x00,
		0x05, 0x00, 0x01, btfwHexData, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE,
		0x00, 0x00, 0x00, btfwHexEndOfFile,
	}
	host.btRam[0] = 0x11
	host.btRam[6] = 0x22
	host.btRam[7] = 0x33

	if err := btTestBus.Init(drv, btfw); err != nil {
		t.Fatalf("BluetoothBus.Init: %v", err)
	}
	wantRam := []byte{0x11, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x22, 0x33}
	if !bytes.Equal(host.btRam[:8], wantRam) {
		t.Fatalf("unaligned BTFW write mismatch: got %x, want %x", host.btRam[:8], wantRam)
	}

	// Position both H2B and B2H rings 4 bytes before the 4 KiB wrap boundary (0xFFC).
	const wrapOff = 0xFFC
	binary.LittleEndian.PutUint32(host.shared[btsdioOffsetH2BIn+0:], wrapOff)
	binary.LittleEndian.PutUint32(host.shared[btsdioOffsetH2BIn+4:], wrapOff)
	binary.LittleEndian.PutUint32(host.shared[btsdioOffsetH2BIn+8:], wrapOff)
	binary.LittleEndian.PutUint32(host.shared[btsdioOffsetH2BIn+12:], wrapOff)

	// Queue a wrapped B2H HCI Command Complete event (6-byte payload -> 8-byte aligned).
	// Header [0x06, 0x00, 0x00, 0x04] at 0xFFC..0xFFF; payload at 0x000..0x007.
	copy(host.shared[btsdioOffsetB2H+wrapOff:], []byte{0x06, 0x00, 0x00, 0x04})
	copy(host.shared[btsdioOffsetB2H+0:], []byte{0x0E, 0x04, 0x01, 0x03, 0x0C, 0x00, 0x00, 0x00})
	binary.LittleEndian.PutUint32(host.shared[btsdioOffsetH2BIn+8:], 8) // b2h_in = 8

	hciReset := [4]byte{0x01, 0x03, 0x0C, 0x00}
	var rxOut [16]byte

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	wn, err := btTestBus.Write(hciReset[:])
	if err != nil || wn != len(hciReset) {
		t.Fatalf("Write: n=%d err=%v", wn, err)
	}
	rn, err := btTestBus.Read(rxOut[:])
	if err != nil {
		t.Fatalf("Read: err=%v", err)
	}

	runtime.ReadMemStats(&after)

	wantEvt := []byte{0x04, 0x0E, 0x04, 0x01, 0x03, 0x0C, 0x00}
	if !bytes.Equal(rxOut[:rn], wantEvt) {
		t.Fatalf("Read wrapped H4 packet = %x, want %x", rxOut[:rn], wantEvt)
	}
	if gotHdr := host.shared[btsdioOffsetH2B+wrapOff : btsdioOffsetH2B+wrapOff+4]; !bytes.Equal(gotHdr, []byte{0x03, 0x00, 0x00, 0x01}) {
		t.Fatalf("H2B wrapped header = %x", gotHdr)
	}
	if gotBody := host.shared[btsdioOffsetH2B : btsdioOffsetH2B+4]; !bytes.Equal(gotBody, []byte{0x03, 0x0C, 0x00, 0x00}) {
		t.Fatalf("H2B wrapped body = %x", gotBody)
	}
	if after.TotalAlloc != before.TotalAlloc {
		t.Fatalf("expected 0 heap bytes allocated on BluetoothBus Read/Write, got %d", after.TotalAlloc-before.TotalAlloc)
	}
}
