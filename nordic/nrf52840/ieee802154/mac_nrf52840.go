//go:build nrf52840

package ieee802154

import (
	"encoding/binary"
	"sync"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/rng"
	regRadio "pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/reg/radio"
)

const (
	aUnitBackoffPeriodUs = 320 // 20 O-QPSK symbols @ 16 us/symbol
	immAckTurnaroundUs   = 192 // 12 symbols turnaround
	defaultAckWaitUs     = 1800
)

// Config configures the nRF52840 IEEE 802.15.4 250 kbps O-QPSK PHY and MAC.
type Config struct {
	Owner        radio.Protocol // Defaults to radio.ProtoIEEE802154 (or ProtoThread / ProtoZigbee)
	Channel      uint8          // 11..26 (default 15 = 2425 MHz)
	PANID        uint16
	ShortAddr    uint16
	ExtendedAddr [8]byte // Big-endian EUI-64; zero derives from FICR.DEVICEID
	Promiscuous  bool
	TxPower      radio.TxPower
	CCAMode      uint8 // radio.CCAModeEdThreshold / CarrierSense
	EDThreshold  uint8 // Default 0x2D (~-75 dBm)
	MinBE        uint8 // Default 3
	MaxBE        uint8 // Default 5
	MaxBackoffs  uint8 // Default 4
	MaxRetries   uint8 // Default 3
}

// DefaultConfig returns standard IEEE 802.15.4-2015 MAC/PHY parameters on channel 15.
func DefaultConfig() Config {
	return Config{
		Owner:       radio.ProtoIEEE802154,
		Channel:     15,
		PANID:       0x1234,
		ShortAddr:   UnassignedShort,
		TxPower:     radio.TxPowerPos4dBm,
		CCAMode:     radio.CCAModeEdThreshold,
		EDThreshold: 0x2D,
		MinBE:       3,
		MaxBE:       5,
		MaxBackoffs: 4,
		MaxRetries:  3,
	}
}

// DeriveFactoryEUI64 derives an IEEE EUI-64 extended address from nRF52840 FICR.DEVICEID
// using Nordic Semiconductor's OUI-like locally administered prefix (F4:CE:36).
func DeriveFactoryEUI64() [8]byte {
	id := nrf52840.DeviceID()
	var eui [8]byte
	eui[0] = 0xF4 | 0x02 // Locally administered unicast EUI-64
	eui[1] = 0xCE
	eui[2] = 0x36
	eui[3] = byte(id >> 32)
	eui[4] = byte(id >> 24)
	eui[5] = byte(id >> 16)
	eui[6] = byte(id >> 8)
	eui[7] = byte(id)
	return eui
}

// Device drives NRF_RADIO in ModeIeee802154_250Kbit and implements the IEEE 802.15.4 MAC.
type Device struct {
	mu      sync.Mutex
	cfg     Config
	opened  bool
	dsn     uint8
	txDMA   [MaxPSDUSize + 4]byte
	rxDMA   [MaxPSDUSize + 4]byte
	ackDMA  [8]byte
}

// New creates a new nRF52840 IEEE 802.15.4 MAC/PHY instance.
func New(cfg Config) (*Device, error) {
	if cfg.Owner == radio.ProtoNone {
		cfg.Owner = radio.ProtoIEEE802154
	}
	if cfg.Channel == 0 {
		cfg.Channel = 15
	}
	if _, err := ChannelFrequencyMHz(cfg.Channel); err != nil {
		return nil, err
	}
	if cfg.ExtendedAddr == ([8]byte{}) {
		cfg.ExtendedAddr = DeriveFactoryEUI64()
	}
	if cfg.MinBE == 0 {
		cfg.MinBE = 3
	}
	if cfg.MaxBE < cfg.MinBE {
		cfg.MaxBE = 5
	}
	if cfg.MaxBackoffs == 0 {
		cfg.MaxBackoffs = 4
	}
	return &Device{
		cfg: cfg,
		dsn: uint8(nrf52840.DeviceID()),
	}, nil
}

// Open acquires NRF_RADIO and programs IEEE 802.15.4 250 kbps O-QPSK registers.
func (d *Device) Open() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.opened {
		return nil
	}
	if err := radio.Acquire(d.cfg.Owner); err != nil {
		return ErrRadioBusy
	}
	d.configurePHYLocked()
	d.opened = true
	return nil
}

// Close releases NRF_RADIO.
func (d *Device) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		return
	}
	radio.Release(d.cfg.Owner)
	d.opened = false
}

func (d *Device) Channel() uint8          { return d.cfg.Channel }
func (d *Device) PANID() uint16           { return d.cfg.PANID }
func (d *Device) ShortAddr() uint16       { return d.cfg.ShortAddr }
func (d *Device) ExtendedAddr() [8]byte   { return d.cfg.ExtendedAddr }

func (d *Device) SetPANID(panID uint16) {
	d.mu.Lock()
	d.cfg.PANID = panID
	d.mu.Unlock()
}

func (d *Device) SetShortAddr(addr uint16) {
	d.mu.Lock()
	d.cfg.ShortAddr = addr
	d.mu.Unlock()
}

func (d *Device) SetChannel(ch uint8) error {
	freq, err := ChannelFrequencyMHz(ch)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg.Channel = ch
	if d.opened {
		_ = radio.SetFrequencyMHz(freq)
	}
	return nil
}

func (d *Device) NextSeq() uint8 {
	d.mu.Lock()
	s := d.dsn
	d.dsn++
	d.mu.Unlock()
	return s
}

func (d *Device) configurePHYLocked() {
	radio.Disable()
	radio.SetFastRampUp(true)
	hw := regRadio.Radio
	hw.Mode.Store(uint32(radio.ModeIeee802154_250Kbit))
	hw.Txpower.Store(uint32(d.cfg.TxPower))
	freq, _ := ChannelFrequencyMHz(d.cfg.Channel)
	_ = radio.SetFrequencyMHz(freq)

	// IEEE 802.15.4 PHY: LFLEN=8 bits, PLEN=2 (32-bit zero preamble), CRCINC=1 (PHR includes 2B FCS).
	hw.Pcnf0.Store(8 | (2 << 24) | (1 << 26))
	// MAXLEN=127, STATLEN=0, BALEN=0, ENDIAN=0 (LE), WHITEEN=0.
	hw.Pcnf1.Store(MaxPSDUSize)
	hw.Sfd.Store(0xA7)

	// 16-bit ITU-T CRC (x^16 + x^12 + x^5 + 1 = 0x11021), SKIPADDR=2 (IEEE 802.15.4), CRCINIT=0.
	hw.Crccnf.Store(2 | (2 << 8))
	hw.Crcpoly.Store(0x11021)
	hw.Crcinit.Store(0x0000)
}

func (d *Device) performCSMACALocked() error {
	be := d.cfg.MinBE
	for nb := uint8(0); nb <= d.cfg.MaxBackoffs; nb++ {
		mask := uint8((1 << be) - 1)
		var rnd [1]byte
		_, _ = rng.RNG.Read(rnd[:])
		slots := uint32(rnd[0] & mask)
		if slots > 0 {
			nrf52840.DelayMicros(slots * aUnitBackoffPeriodUs)
		}
		busy, err := radio.PerformCCA802154(d.cfg.CCAMode, d.cfg.EDThreshold)
		if err != nil {
			return err
		}
		if !busy {
			return nil
		}
		if be < d.cfg.MaxBE {
			be++
		}
	}
	return ErrChannelBusy
}

// EnergyScan measures the IEEE 802.15.4 Energy Detection level (0..255) on each
// channel in channelMask (bits 11..26; 0 defaults to AllChannelsMask), restoring
// the active channel upon completion.
func (d *Device) EnergyScan(channelMask uint32, sampleDuration time.Duration) ([16]uint8, error) {
	var results [16]uint8
	if channelMask == 0 {
		channelMask = AllChannelsMask
	}
	if sampleDuration <= 0 {
		sampleDuration = 2 * time.Millisecond
	}
	iters := uint32(sampleDuration / (128 * time.Microsecond))
	if iters == 0 {
		iters = 1
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		if err := radio.Acquire(d.cfg.Owner); err != nil {
			return results, ErrRadioBusy
		}
		d.opened = true
	}
	origCh := d.cfg.Channel
	d.configurePHYLocked()

	for ch := MinChannel; ch <= MaxChannel; ch++ {
		if (channelMask & (1 << ch)) == 0 {
			continue
		}
		freq, _ := ChannelFrequencyMHz(ch)
		_ = radio.SetFrequencyMHz(freq)
		ed, err := radio.MeasureEnergy802154(iters)
		if err != nil {
			_ = d.restoreChanLocked(origCh)
			return results, err
		}
		results[ch-MinChannel] = ed
	}
	_ = d.restoreChanLocked(origCh)
	return results, nil
}

func (d *Device) restoreChanLocked(ch uint8) error {
	d.cfg.Channel = ch
	freq, err := ChannelFrequencyMHz(ch)
	if err == nil {
		_ = radio.SetFrequencyMHz(freq)
	}
	return err
}

// PerformCCA runs a single 128 us IEEE 802.15.4 Clear Channel Assessment on the active channel.
func (d *Device) PerformCCA() (busy bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		if err := radio.Acquire(d.cfg.Owner); err != nil {
			return true, ErrRadioBusy
		}
		d.opened = true
	}
	d.configurePHYLocked()
	return radio.PerformCCA802154(d.cfg.CCAMode, d.cfg.EDThreshold)
}

// TransmitRawPSDU transmits an already-encoded MAC PSDU (without FCS) using
// unslotted CSMA-CA and optional Immediate-ACK verification.
func (d *Device) TransmitRawPSDU(psdu []byte, waitAck bool, expectedSeq uint8) error {
	if len(psdu) == 0 || len(psdu) > MaxMACFrameLen {
		return ErrFrameTooLarge
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		if err := radio.Acquire(d.cfg.Owner); err != nil {
			return ErrRadioBusy
		}
		d.opened = true
	}
	d.configurePHYLocked()

	// PHR length includes the 2-byte hardware-generated FCS when CRCINC=1.
	d.txDMA[0] = byte(len(psdu) + FCSSize)
	copy(d.txDMA[1:1+len(psdu)], psdu)

	attempts := 1
	if waitAck {
		attempts += int(d.cfg.MaxRetries)
	}

	var lastErr error
	for try := 0; try < attempts; try++ {
		if err := d.performCSMACALocked(); err != nil {
			lastErr = err
			continue
		}
		if err := radio.TransmitPacket(unsafe.Pointer(&d.txDMA[0]), 10_000); err != nil {
			lastErr = err
			continue
		}
		if !waitAck {
			return nil
		}

		// Listen for Immediate-ACK (5-byte PHR+FCF+Seq+FCS -> rxDMA[0] == 5).
		_, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxDMA[0]), defaultAckWaitUs)
		if err == nil && crcOK && d.rxDMA[0] >= 5 {
			fcf := binary.LittleEndian.Uint16(d.rxDMA[1:3])
			if FrameType(fcf&0x07) == FrameAck && d.rxDMA[3] == expectedSeq {
				return nil
			}
		}
		lastErr = ErrNoAck
		nrf52840.DelayMicros(aUnitBackoffPeriodUs * 2)
	}
	return lastErr
}

// TransmitFrame encodes f and transmits it over the air via unslotted CSMA-CA.
func (d *Device) TransmitFrame(f *Frame) error {
	var raw [MaxMACFrameLen]byte
	n, err := EncodeFrame(f, raw[:])
	if err != nil {
		return err
	}
	waitAck := f.AckRequest && f.DstMode != AddrNone && !(f.DstMode == AddrShort && f.DstShort == BroadcastShortAddr)
	return d.TransmitRawPSDU(raw[:n], waitAck, f.Seq)
}

func (d *Device) matchesFilterLocked(f *Frame) bool {
	if d.cfg.Promiscuous || f.Type == FrameBeacon {
		return true
	}
	if f.DstMode == AddrNone {
		return true
	}
	if f.DstPANID != BroadcastPANID && d.cfg.PANID != BroadcastPANID && f.DstPANID != d.cfg.PANID {
		return false
	}
	switch f.DstMode {
	case AddrShort:
		return f.DstShort == BroadcastShortAddr || (d.cfg.ShortAddr != UnassignedShort && f.DstShort == d.cfg.ShortAddr)
	case AddrExtended:
		return f.DstExt == d.cfg.ExtendedAddr
	default:
		return false
	}
}

// ReceiveFrame listens on the active IEEE 802.15.4 channel for up to timeout,
// filtering frames by PAN ID / address and automatically transmitting an
// Immediate-ACK within 192 us when a unicast frame requests acknowledgement.
func (d *Device) ReceiveFrame(timeout time.Duration) (Frame, error) {
	var out Frame
	if timeout <= 0 {
		timeout = 50 * time.Millisecond
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		if err := radio.Acquire(d.cfg.Owner); err != nil {
			return out, ErrRadioBusy
		}
		d.opened = true
	}
	d.configurePHYLocked()

	deadlineUs := uint32(timeout / time.Microsecond)
	start := nrf52840.Micros()

	for {
		elapsed := nrf52840.Micros() - start
		if elapsed >= deadlineUs {
			return out, ErrTimeout
		}
		rssi, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxDMA[0]), deadlineUs-elapsed)
		if err != nil {
			return out, ErrTimeout
		}
		if !crcOK {
			continue
		}
		phrLen := int(d.rxDMA[0] & 0x7F)
		if phrLen < 3+FCSSize || phrLen > MaxPSDUSize {
			continue
		}
		macLen := phrLen - FCSSize
		// Hardware places the LQI byte right after the MAC payload (where FCS was on air).
		lqi := d.rxDMA[1+macLen]

		var parsed Frame
		if _, err := DecodeFrame(d.rxDMA[1:1+macLen], &parsed); err != nil {
			continue
		}
		if !d.matchesFilterLocked(&parsed) {
			continue
		}

		// Automatic Immediate-ACK turnaround for unicast frames with AckRequest set.
		if parsed.AckRequest && !d.cfg.Promiscuous && parsed.Type != FrameAck &&
			!(parsed.DstMode == AddrShort && parsed.DstShort == BroadcastShortAddr) {
			d.ackDMA[0] = 3 + FCSSize
			_, _ = EncodeImmAck(parsed.Seq, false, d.ackDMA[1:4])
			nrf52840.DelayMicros(immAckTurnaroundUs - 40) // 40 us fast TX ramp-up -> 192 us turnaround
			_ = radio.TransmitPacket(unsafe.Pointer(&d.ackDMA[0]), 2_000)
		}

		payloadCopy := make([]byte, len(parsed.Payload))
		copy(payloadCopy, parsed.Payload)
		parsed.Payload = payloadCopy
		parsed.RSSI = rssi
		parsed.LQI = lqi
		return parsed, nil
	}
}
