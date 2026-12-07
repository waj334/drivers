//go:build nrf52840

package ant

import (
	"sync"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	regRadio "pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/reg/radio"
)

type channelState struct {
	assigned   bool
	opened     bool
	paired     bool
	chType     ChannelType
	netIdx     uint8
	rfOffset   uint8
	period     uint16
	id         ChannelID
	pairedID   ChannelID
	txSeq      uint8
	maxRetries uint8
}

// Config configures the nRF52840 ANT transceiver.
type Config struct {
	TxPower    radio.TxPower
	MaxRetries uint8 // Acknowledged/Burst packet retries (default 3)
}

// DefaultConfig returns the default nRF52840 ANT radio configuration (+4 dBm, 3 ACK retries).
func DefaultConfig() Config {
	return Config{
		TxPower:    radio.TxPowerPos4dBm,
		MaxRetries: 3,
	}
}

// Device drives NRF_RADIO in 1 Mbps GFSK mode to implement up to 8 ANT logical channels.
type Device struct {
	mu       sync.Mutex
	cfg      Config
	opened   bool
	networks [MaxNetworks][8]byte
	channels [MaxChannels]channelState
	txBuf    [32]byte
	rxBuf    [32]byte
}

// New creates a new nRF52840 ANT protocol controller.
func New(cfg Config) *Device {
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 3
	}
	d := &Device{cfg: cfg}
	for i := range d.networks {
		d.networks[i] = DefaultPublicNetworkKey
	}
	return d
}

// Open acquires NRF_RADIO for ProtoANT.
func (d *Device) Open() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.opened {
		return nil
	}
	if err := radio.Acquire(radio.ProtoANT); err != nil {
		return ErrRadioBusy
	}
	d.opened = true
	return nil
}

// Close closes all ANT channels and releases NRF_RADIO.
func (d *Device) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		return
	}
	for i := range d.channels {
		d.channels[i].opened = false
	}
	radio.Release(radio.ProtoANT)
	d.opened = false
}

// SetNetworkKey configures the 8-byte ANT Network Key for network slot netIdx (0..3).
func (d *Device) SetNetworkKey(netIdx int, key [8]byte) error {
	if netIdx < 0 || netIdx >= MaxNetworks {
		return ErrInvalidConfig
	}
	d.mu.Lock()
	d.networks[netIdx] = key
	d.mu.Unlock()
	return nil
}

// AssignChannel initializes logical channel ch (0..7) with the given role and network key index.
func (d *Device) AssignChannel(ch int, chType ChannelType, netIdx int) error {
	if ch < 0 || ch >= MaxChannels || netIdx < 0 || netIdx >= MaxNetworks {
		return ErrInvalidChannel
	}
	d.mu.Lock()
	d.channels[ch] = channelState{
		assigned:   true,
		chType:     chType,
		netIdx:     uint8(netIdx),
		rfOffset:   DefaultRFChannel,
		period:     DefaultPeriod,
		maxRetries: d.cfg.MaxRetries,
	}
	d.mu.Unlock()
	return nil
}

// SetChannelID configures the DeviceNumber, DeviceType, and TransmissionType for channel ch.
func (d *Device) SetChannelID(ch int, id ChannelID) error {
	if ch < 0 || ch >= MaxChannels {
		return ErrInvalidChannel
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.channels[ch].assigned {
		return ErrInvalidConfig
	}
	d.channels[ch].id = id
	d.channels[ch].paired = false
	return nil
}

// SetChannelRFFreq sets the 2.4 GHz RF channel offset (0..100 -> 2400..2500 MHz, e.g. 57 for ANT+).
func (d *Device) SetChannelRFFreq(ch int, offsetMHz uint8) error {
	if ch < 0 || ch >= MaxChannels || offsetMHz > MaxRFChannel {
		return ErrInvalidConfig
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.channels[ch].assigned {
		return ErrInvalidConfig
	}
	d.channels[ch].rfOffset = offsetMHz
	return nil
}

// SetChannelPeriod sets the 32.768 kHz message period for channel ch (e.g. 8192 = 4 Hz).
func (d *Device) SetChannelPeriod(ch int, ticks32kHz uint16) error {
	if ch < 0 || ch >= MaxChannels || ticks32kHz == 0 {
		return ErrInvalidConfig
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.channels[ch].assigned {
		return ErrInvalidConfig
	}
	d.channels[ch].period = ticks32kHz
	return nil
}

// OpenChannel activates logical channel ch for transmission and reception.
func (d *Device) OpenChannel(ch int) error {
	if ch < 0 || ch >= MaxChannels {
		return ErrInvalidChannel
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.channels[ch].assigned {
		return ErrInvalidConfig
	}
	if !d.opened {
		if err := radio.Acquire(radio.ProtoANT); err != nil {
			return ErrRadioBusy
		}
		d.opened = true
	}
	d.channels[ch].opened = true
	d.channels[ch].paired = false
	return nil
}

// CloseChannel deactivates logical channel ch.
func (d *Device) CloseChannel(ch int) error {
	if ch < 0 || ch >= MaxChannels {
		return ErrInvalidChannel
	}
	d.mu.Lock()
	d.channels[ch].opened = false
	d.channels[ch].paired = false
	d.mu.Unlock()
	return nil
}

func (d *Device) configureRadioForChannelLocked(c *channelState) {
	radio.Disable()
	radio.SetFastRampUp(true)
	hw := regRadio.Radio
	hw.Mode.Store(uint32(radio.ModeNrf1Mbit))
	hw.Txpower.Store(uint32(d.cfg.TxPower))
	_ = radio.SetFrequencyMHz(2400 + uint16(c.rfOffset))

	// LFLEN=8 bits, S0LEN=0, S1LEN=0, 8-bit preamble.
	hw.Pcnf0.Store(8)
	// MAXLEN=24, STATLEN=0, BALEN=4 (5-byte sync word), ENDIAN=1 (Big-endian), WHITEEN=0.
	hw.Pcnf1.Store(24 | (4 << 16) | (1 << 24))

	base0, prefix0 := DeriveSyncAddress(d.networks[c.netIdx])
	hw.Base0.Store(base0)
	hw.Prefix0.Store(uint32(prefix0))
	hw.Txaddress.Store(0)
	hw.Rxaddresses.Store(1)

	// 16-bit CRC-CCITT (x^16 + x^12 + x^5 + 1 = 0x11021), init 0xFFFF, include address.
	hw.Crccnf.Store(2)
	hw.Crcpoly.Store(0x11021)
	hw.Crcinit.Store(0xFFFF)
}

func (d *Device) effectiveTxIDLocked(c *channelState) ChannelID {
	if (c.chType == ChannelSlave || c.chType == ChannelSlaveRxOnly) && c.paired {
		return c.pairedID
	}
	return c.id
}

// SendBroadcast transmits an 8-byte unacknowledged ANT Broadcast message (0x4E) on channel ch.
func (d *Device) SendBroadcast(ch int, payload [PayloadSize]byte) error {
	if ch < 0 || ch >= MaxChannels {
		return ErrInvalidChannel
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := &d.channels[ch]
	if !c.opened {
		return ErrChannelClosed
	}
	if c.chType == ChannelSlaveRxOnly {
		return ErrInvalidConfig
	}

	d.configureRadioForChannelLocked(c)
	c.txSeq++
	id := d.effectiveTxIDLocked(c)
	_, _ = EncodeWireFrame(id, DataBroadcast, c.txSeq, payload, d.txBuf[:])
	return radio.TransmitPacket(unsafe.Pointer(&d.txBuf[0]), 5_000)
}

func (d *Device) sendReliableLocked(c *channelState, msgType uint8, seq uint8, payload [PayloadSize]byte, ackWaitUs uint32) error {
	if c.chType == ChannelSlaveRxOnly || c.chType == ChannelMasterTxOnly {
		return ErrInvalidConfig
	}
	id := d.effectiveTxIDLocked(c)
	attempts := int(c.maxRetries) + 1
	for try := 0; try < attempts; try++ {
		d.configureRadioForChannelLocked(c)
		_, _ = EncodeWireFrame(id, msgType, seq, payload, d.txBuf[:])
		if err := radio.TransmitPacket(unsafe.Pointer(&d.txBuf[0]), 5_000); err != nil {
			continue
		}
		_, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxBuf[0]), ackWaitUs)
		if err != nil || !crcOK {
			continue
		}
		rxID, rxType, rxSeq, _, decErr := DecodeWireFrame(d.rxBuf[:WireFrameSize])
		if decErr == nil && rxType == dataAckResponse && rxSeq == seq && id.Matches(rxID) {
			return nil
		}
	}
	return ErrTransferFailed
}

// SendAcknowledged transmits an 8-byte ANT Acknowledged Data message (0x4F) and
// waits for an over-the-air ACK response from the peer.
func (d *Device) SendAcknowledged(ch int, payload [PayloadSize]byte, ackTimeout time.Duration) error {
	if ch < 0 || ch >= MaxChannels {
		return ErrInvalidChannel
	}
	if ackTimeout <= 0 {
		ackTimeout = 5 * time.Millisecond
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := &d.channels[ch]
	if !c.opened {
		return ErrChannelClosed
	}
	c.txSeq++
	return d.sendReliableLocked(c, DataAcknowledged, c.txSeq, payload, uint32(ackTimeout/time.Microsecond))
}

// SendBurst transmits an arbitrary-length byte slice as a sequence of back-to-back
// 8-byte ANT Burst Data packets (0x50) with 3-bit rolling sequence numbers and per-packet ACK.
func (d *Device) SendBurst(ch int, data []byte, ackTimeout time.Duration) error {
	if ch < 0 || ch >= MaxChannels {
		return ErrInvalidChannel
	}
	if len(data) == 0 {
		return ErrInvalidConfig
	}
	if ackTimeout <= 0 {
		ackTimeout = 5 * time.Millisecond
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := &d.channels[ch]
	if !c.opened {
		return ErrChannelClosed
	}

	totalPkts := (len(data) + PayloadSize - 1) / PayloadSize
	waitUs := uint32(ackTimeout / time.Microsecond)
	for pkt := 0; pkt < totalPkts; pkt++ {
		var blk [PayloadSize]byte
		off := pkt * PayloadSize
		rem := len(data) - off
		if rem > PayloadSize {
			rem = PayloadSize
		}
		copy(blk[:rem], data[off:off+rem])
		seq := NextBurstSequence(pkt, totalPkts)
		if err := d.sendReliableLocked(c, DataBurst, seq, blk, waitUs); err != nil {
			return err
		}
	}
	return nil
}

// Receive listens on channel ch for up to timeout, performing wildcard Slave
// ChannelID pairing and automatic ACK turnaround for Acknowledged/Burst frames.
func (d *Device) Receive(ch int, timeout time.Duration) (Message, error) {
	var out Message
	if ch < 0 || ch >= MaxChannels {
		return out, ErrInvalidChannel
	}
	if timeout <= 0 {
		timeout = 250 * time.Millisecond
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	c := &d.channels[ch]
	if !c.opened {
		return out, ErrChannelClosed
	}

	d.configureRadioForChannelLocked(c)
	deadlineUs := uint32(timeout / time.Microsecond)
	start := nrf52840.Micros()

	for {
		elapsed := nrf52840.Micros() - start
		if elapsed >= deadlineUs {
			return out, ErrTimeout
		}
		remUs := deadlineUs - elapsed
		rssi, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxBuf[0]), remUs)
		if err != nil {
			return out, ErrTimeout
		}
		if !crcOK {
			continue
		}
		rxID, msgType, seq, payload, decErr := DecodeWireFrame(d.rxBuf[:WireFrameSize])
		if decErr != nil || msgType == dataAckResponse {
			continue
		}
		filter := c.id
		if c.paired {
			filter = c.pairedID
		}
		if !filter.Matches(rxID) {
			continue
		}
		if !c.paired && (c.chType == ChannelSlave || c.chType == ChannelSlaveRxOnly) {
			c.pairedID = rxID
			c.paired = true
		}

		// Automatic turnaround ACK for bidirectional channels receiving Acknowledged or Burst data.
		if (msgType == DataAcknowledged || msgType == DataBurst) && c.chType != ChannelSlaveRxOnly {
			var zero [PayloadSize]byte
			_, _ = EncodeWireFrame(rxID, dataAckResponse, seq, zero, d.txBuf[:])
			_ = radio.TransmitPacket(unsafe.Pointer(&d.txBuf[0]), 2_000)
		}

		return Message{
			Channel:   uint8(ch),
			Type:      msgType,
			Sequence:  seq,
			ChannelID: rxID,
			Payload:   payload,
			RSSI:      rssi,
		}, nil
	}
}
