//go:build nrf52840

package mesh

import (
	"sync"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	regRadio "pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/reg/radio"
	pmesh "pkg.si-go.dev/drivers/protocol/bluetooth/mesh"
)

// Node is a Bluetooth Mesh node on the nRF52840: the portable stack over a
// RadioBearer with NRF_ECB AES.
type Node = pmesh.Node[*RadioBearer, crypto.ECB]

var _ pmesh.Bearer = (*RadioBearer)(nil)

const (
	bleAdvAccessAddr uint32 = 0x8E89BED6
	bleAdvCRCInit    uint32 = 0x00555555
	pduAdvNonConnInd byte   = 0x02
)

var primaryAdvChans = [3]struct {
	ch   uint8
	freq uint16
}{
	{37, 2402},
	{38, 2426},
	{39, 2480},
}

// RadioBearerConfig configures the nRF52840 BLE Advertising Bearer (ADV/PB-ADV)
// for Bluetooth Mesh over NRF_RADIO.
type RadioBearerConfig struct {
	TxPower     radio.TxPower
	TxRepeats   int           // Retransmissions across channels 37/38/39 (default 2)
	RepeatDelay time.Duration // Inter-burst delay (default 10 ms)
}

// DefaultRadioBearerConfig returns the recommended nRF52840 Mesh ADV bearer settings.
func DefaultRadioBearerConfig() RadioBearerConfig {
	return RadioBearerConfig{
		TxPower:     radio.TxPowerPos4dBm,
		TxRepeats:   2,
		RepeatDelay: 10 * time.Millisecond,
	}
}

// RadioBearer drives NRF_RADIO directly in BLE 1M non-connectable advertising
// and passive scanning mode to send and receive Bluetooth Mesh PDUs (0x29, 0x2A, 0x2B).
type RadioBearer struct {
	mu      sync.Mutex
	cfg     RadioBearerConfig
	opened  bool
	advAddr [6]byte // LE wire order static random address
	txBuf   [48]byte
	rxBuf   [64]byte
}

// NewRadioBearer creates a new nRF52840 hardware BLE Mesh Advertising Bearer.
func NewRadioBearer(cfg RadioBearerConfig) *RadioBearer {
	if cfg.TxRepeats <= 0 {
		cfg.TxRepeats = 1
	}
	return &RadioBearer{cfg: cfg}
}

// Open acquires NRF_RADIO for ProtoMesh and initializes the node's static random BLE address.
func (b *RadioBearer) Open() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opened {
		return nil
	}
	if err := radio.Acquire(radio.ProtoMesh); err != nil {
		return err
	}
	addr, _ := nrf52840.DeviceAddr()
	// Ensure static random address bits [47:46] == 0b11 in LE wire order (byte 5).
	addr[5] |= 0xC0
	b.advAddr = addr
	b.opened = true
	return nil
}

// Close releases NRF_RADIO ownership.
func (b *RadioBearer) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.opened {
		return
	}
	radio.Release(radio.ProtoMesh)
	b.opened = false
}

func (b *RadioBearer) configureBLEAdvChannelLocked(ch uint8, freqMHz uint16) {
	radio.Disable()
	radio.SetFastRampUp(true)
	hw := regRadio.Radio
	hw.Mode.Store(uint32(radio.ModeBle1Mbit))
	hw.Txpower.Store(uint32(b.cfg.TxPower))
	_ = radio.SetFrequencyMHz(freqMHz)

	// BLE 1M packet layout: S0=1 byte, LENGTH=8 bits, S1=0 bits, little-endian, whitening enabled.
	hw.Pcnf0.Store(8 | (1 << 8) | (0 << 16) | (0 << 24)) // LFLEN=8, S0LEN=1, S1LEN=0, PLEN=8-bit
	// MAXLEN=37 (6B AdvA + 31B AdvData), STATLEN=0, BALEN=3, ENDIAN=0 (LE), WHITEEN=1
	hw.Pcnf1.Store(37 | (3 << 16) | (1 << 25))

	hw.Base0.Store((bleAdvAccessAddr & 0x00FFFFFF) << 8)
	hw.Prefix0.Store((bleAdvAccessAddr >> 24) & 0xFF)
	hw.Txaddress.Store(0)
	hw.Rxaddresses.Store(1)

	// 24-bit BLE CRC (x^24 + x^10 + x^9 + x^6 + x^4 + x^3 + x + 1 = 0x00065B), skip address.
	hw.Crccnf.Store(3 | (1 << 8))
	hw.Crcpoly.Store(0x00065B)
	hw.Crcinit.Store(bleAdvCRCInit)
	hw.Datawhiteiv.Store(uint32(ch) & 0x3F)
}

// SendAD broadcasts a single Bluetooth Mesh AD structure (0x29, 0x2A, or 0x2B)
// across BLE primary advertising channels 37, 38, and 39 inside ADV_NONCONN_IND.
func (b *RadioBearer) SendAD(adType uint8, payload []byte) error {
	if len(payload) == 0 || 2+len(payload) > 31 {
		return ErrPayloadTooBig
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.opened {
		if err := radio.Acquire(radio.ProtoMesh); err != nil {
			return err
		}
		addr, _ := nrf52840.DeviceAddr()
		addr[5] |= 0xC0
		b.advAddr = addr
		b.opened = true
	}

	adLen := 2 + len(payload)
	// S0: PDU Type = ADV_NONCONN_IND (0x02) | TxAdd=1 (random address, bit 6 = 0x40).
	b.txBuf[0] = pduAdvNonConnInd | 0x40
	b.txBuf[1] = byte(6 + adLen)
	copy(b.txBuf[2:8], b.advAddr[:])
	b.txBuf[8] = byte(1 + len(payload))
	b.txBuf[9] = adType
	copy(b.txBuf[10:10+len(payload)], payload)

	for rep := 0; rep < b.cfg.TxRepeats; rep++ {
		for _, c := range primaryAdvChans {
			b.configureBLEAdvChannelLocked(c.ch, c.freq)
			if err := radio.TransmitPacket(unsafe.Pointer(&b.txBuf[0]), 5_000); err != nil {
				return err
			}
		}
		if rep+1 < b.cfg.TxRepeats && b.cfg.RepeatDelay > 0 {
			time.Sleep(b.cfg.RepeatDelay)
		}
	}
	return nil
}

// Poll listens on BLE advertising channels 37/38/39 for up to windowPerChannel
// and dispatches any received ADTypeMeshMessage (0x2A) frames to node.HandleAdvertisingPDU,
// returning the number of valid Mesh AD structures observed.
//
// The bearer lock covers only channel setup and the hardware receive. Each
// advertisement is copied out before the lock is released, so the node can
// relay or publish through SendAD on this same bearer while handling it.
func (b *RadioBearer) Poll(node *Node, windowPerChannel time.Duration) (int, error) {
	if windowPerChannel <= 0 {
		windowPerChannel = 15 * time.Millisecond
	}
	b.mu.Lock()
	opened := b.opened
	b.mu.Unlock()
	if !opened {
		return 0, ErrUnprovisioned
	}

	winUs := uint32(windowPerChannel / time.Microsecond)
	received := 0
	for _, c := range primaryAdvChans {
		var pdu [pmesh.MaxAdvertisingPDU]byte
		n := 0
		b.mu.Lock()
		if !b.opened {
			b.mu.Unlock()
			break
		}
		b.configureBLEAdvChannelLocked(c.ch, c.freq)
		_, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&b.rxBuf[0]), winUs)
		if err == nil && crcOK {
			pduLen := int(b.rxBuf[1] & 0x3F)
			if pduLen >= 8 && 2+pduLen <= len(b.rxBuf) {
				n = copy(pdu[:], b.rxBuf[:2+pduLen])
			}
		}
		b.mu.Unlock()
		if n > 0 {
			received += node.HandleAdvertisingPDU(pdu[:n])
		}
	}
	return received, nil
}
