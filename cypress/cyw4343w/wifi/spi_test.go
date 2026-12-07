package wifi

import (
	"cache"
	"encoding/binary"
	"net/device"
	"pool"
	"runtime"
	"testing"
)

func TestSPICommand(t *testing.T) {
	for _, tc := range []struct {
		write    bool
		function busFunctionType
		address  uint32
		length   uint32
		want     uint32
	}{
		{false, busFunction, spiReadTestRegister, 4, 0x4000A004},
		{true, busFunction, spiBusControl, 4, 0xC0000004},
		{false, backplaneFunction, 0x1000E, 1, 0x58007001},
		{true, wlanFunction, 0, 2048, 0xE0000000}, // 2048 is encoded as 0
	} {
		if got := spiCommand(tc.write, tc.function, tc.address, tc.length); got != tc.want {
			t.Errorf("spiCommand(%v, %d, %#x, %d) = %#08x, want %#08x",
				tc.write, tc.function, tc.address, tc.length, got, tc.want)
		}
	}
	if got := swap16(0xFEEDBEAD); got != 0xBEADFEED {
		t.Errorf("swap16 = %#08x", got)
	}
}

// fakeSPIHost simulates the chip's gSPI functions in memory with zero heap
// allocations: the F0 status and interrupt registers, F1 backplane reads
// (with the response delay) and the F2 FIFOs.
type fakeSPIHost struct {
	rxFrame    [128]byte
	rxFrameLen int
	rxSent     bool
	irqPending bool
	txCount    int
	badCmds    int
}

func (h *fakeSPIHost) Write(cmd uint32, data []byte) error {
	function := busFunctionType(cmd >> 28 & 3)
	length := int(cmd & 0x7FF)
	if length == 0 {
		length = spiMaxTransfer
	}
	if cmd>>31 == 0 || length > len(data) {
		h.badCmds++
	}
	if function == wlanFunction {
		h.txCount++
	}
	return nil
}

func (h *fakeSPIHost) Read(cmd uint32, data []byte) error {
	function := busFunctionType(cmd >> 28 & 3)
	address := cmd >> 11 & 0x1FFFF
	if cmd>>31 != 0 {
		h.badCmds++
	}
	clear(data)
	pending := h.irqPending && !h.rxSent
	switch function {
	case busFunction:
		var v uint32
		switch address {
		case spiStatusRegister:
			v = spiStatusF2RxReady
			if pending {
				v |= spiStatusF2PktAvail | uint32(h.rxFrameLen)<<spiStatusF2PktLenShift
			}
		case spiInterruptRegister:
			if pending {
				v = spiF2PacketAvailable
			}
		}
		binary.LittleEndian.PutUint32(data, v)
	case backplaneFunction:
		if len(data) < spiResponseDelay+4 {
			h.badCmds++
			return nil
		}
		var v uint32
		switch {
		case address == sdioSleepCsr:
			v = sbsdioSlpcsrKeepWlKso | sbsdioSlpcsrWlDevon
		case address&sbOftAddrMask == 0x2020 && pending:
			v = iHmbSwMask
		}
		binary.LittleEndian.PutUint32(data[spiResponseDelay:], v)
	case wlanFunction:
		if pending && len(data) == h.rxFrameLen {
			copy(data, h.rxFrame[:h.rxFrameLen])
			h.rxSent = true
			h.irqPending = false
		} else {
			h.badCmds++
		}
	}
	return nil
}

var (
	spiTestHost fakeSPIHost
	spiTestDrv  Cyw4343w[*SPIBus[*fakeSPIHost], cache.NoCache]
)

func TestSPIDataAndEventHotPathZeroAlloc(t *testing.T) {
	txPool := pool.MustNewFixed[cache.NoCache](testTxMem[:], 256, 32)
	rxPool := pool.MustNewFixed[cache.NoCache](testRxMem[:], 256, 32)
	ctrlPool := pool.MustNewFixed[cache.NoCache](testCtrlMem[:], 256, 32)

	host := &spiTestHost
	drv := &spiTestDrv
	bus := NewSPIBus(host)
	bus.word32 = true
	var dummyImg [4]byte
	if err := drv.Configure(Config[*SPIBus[*fakeSPIHost], cache.NoCache]{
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
	drv.busSleepEnabled = true
	drv.txSeq = 1
	drv.txMax = 16

	var rxCount int
	drv.SetRxCallback(func(frame device.RxFrame) {
		rxCount++
		frame.Release()
	})

	// A valid SDPCM + BDC + 14-byte Ethernet data frame (total 30 bytes).
	const totalLen = uint16(12 + 4 + 14)
	binary.LittleEndian.PutUint16(host.rxFrame[0:2], totalLen)
	binary.LittleEndian.PutUint16(host.rxFrame[2:4], ^totalLen)
	host.rxFrame[4] = 1          // seq
	host.rxFrame[5] = dataHeader // channel 2 (data)
	host.rxFrame[7] = 12         // header length
	host.rxFrame[9] = 32         // credit grant
	host.rxFrame[12] = bdcFlagVersion
	host.rxFrameLen = int(totalLen)

	var ethTx [32]byte
	ethTx[12] = 0x08

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)

	for i := 0; i < 20; i++ {
		host.rxSent = false
		host.irqPending = true
		if err := drv.Poll(); err != nil {
			t.Fatal(err)
		}
		if err := drv.SendEthernet(ethTx[:]); err != nil {
			t.Fatal(err)
		}
	}

	runtime.ReadMemStats(&after)

	if rxCount != 20 || host.txCount != 20 || host.badCmds != 0 {
		t.Fatalf("unexpected counts: rx=%d tx=%d bad=%d", rxCount, host.txCount, host.badCmds)
	}
	if rxPool.Stats().InUse != 0 || txPool.Stats().InUse != 0 {
		t.Fatalf("pool leak: rx=%+v tx=%+v", rxPool.Stats(), txPool.Stats())
	}
	if after.TotalAlloc != before.TotalAlloc {
		t.Fatalf("expected 0 heap bytes allocated on the gSPI Poll/RX/TX path, got %d bytes",
			after.TotalAlloc-before.TotalAlloc)
	}
}
