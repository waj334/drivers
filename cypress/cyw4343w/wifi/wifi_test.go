package wifi

import (
	"cache"
	"encoding/binary"
	"net/device"
	"pool"
	"runtime"
	"testing"

	"pkg.si-go.dev/chip/core/hal/sdio"
)

// fakeSDIOHost simulates an SDIO F2/F1 bus in memory with zero heap allocations.
type fakeSDIOHost struct {
	rxFrame    [128]byte
	rxFrameLen int
	rxSent     bool
	irqPending bool
	txCount    int
}

func (h *fakeSDIOHost) SetBusSpeed(sdio.BusSpeed) error { return nil }
func (h *fakeSDIOHost) SetBusWidth(sdio.BusWidth) error { return nil }
func (h *fakeSDIOHost) SetClockFrequency(uint32) error  { return nil }

func (h *fakeSDIOHost) SendCommand(cmd sdio.Command) (sdio.Response, error) {
	var resp sdio.Response
	if cmd.Class == sdio.CMD52 {
		// Return R5 with KSO + WlDevon + Func2 ready bits set and no error flags.
		val := uint32(sbsdioSlpcsrKeepWlKso | sbsdioSlpcsrWlDevon | sdioFuncEnable2)
		resp[0] = val
		return resp, nil
	}

	// CMD53: decode function, read/write, address.
	rw := (cmd.Argument >> 31) & 1
	fn := (cmd.Argument >> 28) & 0x7
	addr := (cmd.Argument >> 9) & 0x1FFFF

	if rw == 0 {
		// Read
		if fn == uint32(backplaneFunction) {
			// Interrupt status register at sdiodCoreBase + 0x20 -> 0x2020 (with 24B flag 0x8000 -> 0xA020)
			if addr&0x7FFF == 0x2020 && h.irqPending && !h.rxSent {
				binary.LittleEndian.PutUint32(cmd.Data, iHmbSwMask)
			} else {
				clear(cmd.Data)
			}
			return resp, nil
		}
		if fn == uint32(wlanFunction) {
			if !h.rxSent && h.rxFrameLen > 0 {
				if len(cmd.Data) == initialRead {
					copy(cmd.Data, h.rxFrame[:initialRead])
				} else {
					copy(cmd.Data, h.rxFrame[initialRead:h.rxFrameLen])
					h.rxSent = true
					h.irqPending = false
				}
			} else {
				clear(cmd.Data)
			}
			return resp, nil
		}
	} else {
		// Write
		if fn == uint32(wlanFunction) {
			h.txCount++
		}
	}
	return resp, nil
}

var (
	testTxMem   [4 * 256]byte
	testRxMem   [4 * 256]byte
	testCtrlMem [4 * 256]byte
	testHost    fakeSDIOHost
	testDrv     Cyw4343w[*SDIOBus[*fakeSDIOHost], cache.NoCache]
)

func TestWifiDataAndEventHotPathZeroAlloc(t *testing.T) {
	txPool := pool.MustNewFixed[cache.NoCache](testTxMem[:], 256, 32)
	rxPool := pool.MustNewFixed[cache.NoCache](testRxMem[:], 256, 32)
	ctrlPool := pool.MustNewFixed[cache.NoCache](testCtrlMem[:], 256, 32)

	host := &testHost
	drv := &testDrv
	var dummyImg [4]byte
	bus, err := NewSDIOBus(host, SDIOBusConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Configure(Config[*SDIOBus[*fakeSDIOHost], cache.NoCache]{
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
	drv.chipId = 43430
	drv.busIsUp = true
	drv.busSleepEnabled = true
	drv.txSeq = 1
	drv.txMax = 16

	var rxCount int
	drv.SetRxCallback(func(frame device.RxFrame) {
		rxCount++
		// Verify idempotent Release on value copies (and zero-frame Release).
		dup := frame
		frame.Release()
		dup.Release()
		var zero device.RxFrame
		zero.Release()
	})

	// Build a valid SDPCM + BDC + 14-byte Ethernet data frame (total 30 bytes).
	const totalLen = uint16(12 + 4 + 14)
	binary.LittleEndian.PutUint16(host.rxFrame[0:2], totalLen)
	binary.LittleEndian.PutUint16(host.rxFrame[2:4], ^totalLen)
	host.rxFrame[4] = 1          // seq
	host.rxFrame[5] = dataHeader // channel 2 (data)
	host.rxFrame[7] = 12         // header length
	host.rxFrame[8] = 0          // flow control
	host.rxFrame[9] = 32         // credit grant
	host.rxFrame[12] = bdcFlagVersion
	host.rxFrameLen = int(totalLen)

	var ethTx [32]byte
	ethTx[12] = 0x08
	ethTx[13] = 0x00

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

		w := drv.events.WatchOne(wlcELink)
		if w == nil {
			t.Fatal("expected event waiter")
		}
		drv.events.Unwatch(w)
	}

	runtime.ReadMemStats(&after)

	if rxCount != 20 || host.txCount != 20 {
		t.Fatalf("unexpected counts: rx=%d tx=%d", rxCount, host.txCount)
	}
	if rxPool.Stats().InUse != 0 || txPool.Stats().InUse != 0 {
		t.Fatalf("pool leak: rx=%+v tx=%+v", rxPool.Stats(), txPool.Stats())
	}
	if after.TotalAlloc != before.TotalAlloc {
		t.Fatalf("expected 0 heap bytes allocated on Wi-Fi Poll/RX/TX/Watch hot path, got %d bytes",
			after.TotalAlloc-before.TotalAlloc)
	}
}
