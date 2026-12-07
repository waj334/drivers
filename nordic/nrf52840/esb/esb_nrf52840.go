//go:build nrf52840

package esb

import (
	"sync"
	"time"
	"unsafe"

	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	regRadio "pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/reg/radio"
)

type pipeDupState struct {
	lastPID uint8
	lastCRC uint32
	valid   bool
}

type ackPayloadSlot struct {
	pending bool
	len     uint8
	data    [MaxExtendedPayload]byte
}

// Device drives NRF_RADIO in Enhanced ShockBurst (PTX or PRX) mode.
type Device struct {
	mu      sync.Mutex
	cfg     Config
	opened  bool
	txPID   [MaxPipes]uint8
	rxDup   [MaxPipes]pipeDupState
	ackSlot [MaxPipes]ackPayloadSlot
	txDMA   [MaxExtendedPayload + 4]byte
	rxDMA   [MaxExtendedPayload + 4]byte
}

// New creates a new Enhanced ShockBurst controller with the given configuration.
func New(cfg Config) (*Device, error) {
	if cfg.RFChannel > 100 {
		return nil, ErrInvalidConfig
	}
	if cfg.MaxPayloadLen == 0 {
		cfg.MaxPayloadLen = MaxLegacyPayload
	}
	if cfg.MaxPayloadLen > MaxExtendedPayload {
		return nil, ErrInvalidConfig
	}
	if cfg.Addresses.AddrLen == 0 {
		cfg.Addresses = DefaultPipeAddresses()
	}
	if cfg.Addresses.AddrLen < 3 || cfg.Addresses.AddrLen > 5 {
		return nil, ErrInvalidConfig
	}
	if cfg.AckWaitTimeout <= 0 {
		cfg.AckWaitTimeout = 500 * time.Microsecond
	}
	if cfg.RetransmitDelay <= 0 {
		cfg.RetransmitDelay = 600 * time.Microsecond
	}
	return &Device{cfg: cfg}, nil
}

func mapTxPower(dbm int8) radio.TxPower {
	switch {
	case dbm >= 8:
		return radio.TxPowerPos8dBm
	case dbm == 7:
		return radio.TxPowerPos7dBm
	case dbm >= 6:
		return radio.TxPowerPos6dBm
	case dbm == 5:
		return radio.TxPowerPos5dBm
	case dbm >= 4:
		return radio.TxPowerPos4dBm
	case dbm == 3:
		return radio.TxPowerPos3dBm
	case dbm >= 2:
		return radio.TxPowerPos2dBm
	case dbm >= 0:
		return radio.TxPower0dBm
	case dbm >= -4:
		return radio.TxPowerNeg4dBm
	case dbm >= -8:
		return radio.TxPowerNeg8dBm
	case dbm >= -12:
		return radio.TxPowerNeg12dBm
	case dbm >= -16:
		return radio.TxPowerNeg16dBm
	case dbm >= -20:
		return radio.TxPowerNeg20dBm
	default:
		return radio.TxPowerNeg40dBm
	}
}

// Open claims NRF_RADIO for ProtoESB and programs pipe addresses, PCF, and CRC registers.
func (d *Device) Open() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.opened {
		return nil
	}
	if err := radio.Acquire(radio.ProtoESB); err != nil {
		return ErrRadioBusy
	}
	d.applyHardwareConfigLocked()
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
	radio.Release(radio.ProtoESB)
	d.opened = false
}

// SetRFChannel changes the active 2.4 GHz channel (0..100 -> 2400..2500 MHz).
func (d *Device) SetRFChannel(ch uint8) error {
	if ch > 100 {
		return ErrInvalidConfig
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg.RFChannel = ch
	if d.opened {
		_ = radio.SetFrequencyMHz(2400 + uint16(ch))
	}
	return nil
}

func (d *Device) applyHardwareConfigLocked() {
	radio.Disable()
	radio.SetFastRampUp(true)
	hw := regRadio.Radio

	if d.cfg.Bitrate == Bitrate2Mbps {
		hw.Mode.Store(uint32(radio.ModeNrf2Mbit))
	} else {
		hw.Mode.Store(uint32(radio.ModeNrf1Mbit))
	}
	hw.Txpower.Store(uint32(mapTxPower(d.cfg.TxPowerdBm)))
	_ = radio.SetFrequencyMHz(2400 + uint16(d.cfg.RFChannel))

	lfBits := uint32(6)
	if d.cfg.MaxPayloadLen > MaxLegacyPayload {
		lfBits = 8
	}
	// LFLEN=6 or 8, S0LEN=0, S1LEN=3 bits (PID[1:0] + NO_ACK), S1INCL=Automatic(0), PLEN=8-bit.
	hw.Pcnf0.Store(lfBits | (3 << 16))

	baseLen := uint32(d.cfg.Addresses.AddrLen - 1)
	// MAXLEN=MaxPayloadLen, STATLEN=0, BALEN=baseLen, ENDIAN=1 (Big-endian), WHITEEN=0.
	hw.Pcnf1.Store(uint32(d.cfg.MaxPayloadLen) | (baseLen << 16) | (1 << 24))

	hw.Base0.Store(EncodeBaseAddress(d.cfg.Addresses.BaseAddr0, uint8(baseLen)))
	hw.Base1.Store(EncodeBaseAddress(d.cfg.Addresses.BaseAddr1, uint8(baseLen)))

	p0 := uint32(ReverseBits8(d.cfg.Addresses.Prefixes[0])) |
		(uint32(ReverseBits8(d.cfg.Addresses.Prefixes[1])) << 8) |
		(uint32(ReverseBits8(d.cfg.Addresses.Prefixes[2])) << 16) |
		(uint32(ReverseBits8(d.cfg.Addresses.Prefixes[3])) << 24)
	p1 := uint32(ReverseBits8(d.cfg.Addresses.Prefixes[4])) |
		(uint32(ReverseBits8(d.cfg.Addresses.Prefixes[5])) << 8) |
		(uint32(ReverseBits8(d.cfg.Addresses.Prefixes[6])) << 16) |
		(uint32(ReverseBits8(d.cfg.Addresses.Prefixes[7])) << 24)
	hw.Prefix0.Store(p0)
	hw.Prefix1.Store(p1)
	hw.Rxaddresses.Store(uint32(d.cfg.Addresses.RxPipesMask))

	switch d.cfg.CRC {
	case CRCOff:
		hw.Crccnf.Store(0)
	case CRC8Bit:
		hw.Crccnf.Store(1)
		hw.Crcpoly.Store(0x107)
		hw.Crcinit.Store(0xFF)
	case CRC24Bit:
		hw.Crccnf.Store(3)
		hw.Crcpoly.Store(0x00065B)
		hw.Crcinit.Store(0x555555)
	default:
		// Standard nRF24L01+ / ESB CRC-16-CCITT (x^16 + x^12 + x^5 + 1).
		hw.Crccnf.Store(2)
		hw.Crcpoly.Store(0x11021)
		hw.Crcinit.Store(0xFFFF)
	}
}

// QueueAckPayload stages an optional piggybacked payload to be returned in the
// next automatic PRX ACK transmitted on pipe (0..7).
func (d *Device) QueueAckPayload(pipe uint8, payload []byte) error {
	if pipe >= MaxPipes {
		return ErrInvalidPipe
	}
	if len(payload) > int(d.cfg.MaxPayloadLen) {
		return ErrInvalidPayload
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ackSlot[pipe].pending = true
	d.ackSlot[pipe].len = uint8(len(payload))
	copy(d.ackSlot[pipe].data[:], payload)
	return nil
}

// Send transmits payload on pipe (0..7) in PTX mode. When noAck is false (or
// SelectiveAutoAck is disabled), Send waits for an ACK from the PRX and retries
// up to Config.RetransmitCount times, returning any piggybacked ACK payload.
func (d *Device) Send(pipe uint8, payload []byte, noAck bool) ([]byte, error) {
	if pipe >= MaxPipes {
		return nil, ErrInvalidPipe
	}
	if len(payload) == 0 || len(payload) > int(d.cfg.MaxPayloadLen) {
		return nil, ErrInvalidPayload
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		if err := radio.Acquire(radio.ProtoESB); err != nil {
			return nil, ErrRadioBusy
		}
		d.opened = true
	}
	d.applyHardwareConfigLocked()

	pid := d.txPID[pipe]
	d.txPID[pipe] = (pid + 1) & 0x03

	expectAck := !(d.cfg.SelectiveAutoAck && noAck)
	d.txDMA[0] = byte(len(payload))
	d.txDMA[1] = PackS1(pid, noAck, d.cfg.SelectiveAutoAck)
	copy(d.txDMA[2:], payload)

	hw := regRadio.Radio
	hw.Txaddress.Store(uint32(pipe))

	attempts := 1
	if expectAck {
		attempts += int(d.cfg.RetransmitCount)
	}
	ackWaitUs := uint32(d.cfg.AckWaitTimeout / time.Microsecond)

	for try := 0; try < attempts; try++ {
		if err := radio.TransmitPacket(unsafe.Pointer(&d.txDMA[0]), 5_000); err != nil {
			return nil, err
		}
		if !expectAck {
			return nil, nil
		}

		hw.Rxaddresses.Store(1 << pipe)
		_, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxDMA[0]), ackWaitUs)
		if err == nil && crcOK {
			ackLen := int(d.rxDMA[0])
			if ackLen > int(d.cfg.MaxPayloadLen) {
				ackLen = int(d.cfg.MaxPayloadLen)
			}
			var ackOut []byte
			if ackLen > 0 {
				ackOut = make([]byte, ackLen)
				copy(ackOut, d.rxDMA[2:2+ackLen])
			}
			return ackOut, nil
		}

		if try+1 < attempts && d.cfg.RetransmitDelay > 0 {
			nrf52840.DelayMicros(uint32(d.cfg.RetransmitDelay / time.Microsecond))
		}
	}
	return nil, ErrNoAck
}

// Receive listens in PRX mode across all enabled pipes in Addresses.RxPipesMask
// for up to timeout, automatically transmitting an ACK (with any queued ACK payload)
// and filtering duplicate retransmissions.
func (d *Device) Receive(timeout time.Duration) (Packet, error) {
	var pkt Packet
	if timeout <= 0 {
		timeout = 50 * time.Millisecond
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.opened {
		if err := radio.Acquire(radio.ProtoESB); err != nil {
			return pkt, ErrRadioBusy
		}
		d.opened = true
	}
	d.applyHardwareConfigLocked()

	hw := regRadio.Radio
	deadlineUs := uint32(timeout / time.Microsecond)
	start := nrf52840.Micros()

	for {
		elapsed := nrf52840.Micros() - start
		if elapsed >= deadlineUs {
			return pkt, ErrTimeout
		}
		hw.Rxaddresses.Store(uint32(d.cfg.Addresses.RxPipesMask))
		rssi, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&d.rxDMA[0]), deadlineUs-elapsed)
		if err != nil {
			return pkt, ErrTimeout
		}
		if !crcOK {
			continue
		}

		pipe := uint8(hw.Rxmatch.Load() & 0x07)
		length := int(d.rxDMA[0])
		if length > int(d.cfg.MaxPayloadLen) {
			continue
		}
		pid, noAck := UnpackS1(d.rxDMA[1], d.cfg.SelectiveAutoAck)
		rxCRC := hw.Rxcrc.Load()

		// Auto-ACK turnaround if packet requests acknowledgement.
		if !noAck {
			hw.Txaddress.Store(uint32(pipe))
			if d.ackSlot[pipe].pending {
				aLen := d.ackSlot[pipe].len
				d.txDMA[0] = aLen
				d.txDMA[1] = PackS1(pid, true, true)
				copy(d.txDMA[2:2+aLen], d.ackSlot[pipe].data[:aLen])
				d.ackSlot[pipe].pending = false
			} else {
				d.txDMA[0] = 0
				d.txDMA[1] = PackS1(pid, true, true)
			}
			_ = radio.TransmitPacket(unsafe.Pointer(&d.txDMA[0]), 2_000)
		}

		// Duplicate filter: if (PID, CRC) matches previous packet on this pipe, re-ACKed above; continue listening.
		dup := &d.rxDup[pipe]
		if dup.valid && dup.lastPID == pid && dup.lastCRC == rxCRC {
			continue
		}
		dup.valid = true
		dup.lastPID = pid
		dup.lastCRC = rxCRC

		out := make([]byte, length)
		copy(out, d.rxDMA[2:2+length])
		return Packet{
			Pipe:    pipe,
			PID:     pid,
			NoAck:   noAck,
			RSSI:    rssi,
			Payload: out,
		}, nil
	}
}

// RawTransceiver provides direct 2.4 GHz proprietary GFSK packet transmission
// and reception across 2360..2500 MHz under ProtoProprietary.
type RawTransceiver struct {
	mu     sync.Mutex
	cfg    RawProprietaryConfig
	opened bool
	dmaBuf [258]byte
}

// NewRawTransceiver creates a custom 2.4 GHz proprietary transceiver.
func NewRawTransceiver(cfg RawProprietaryConfig) (*RawTransceiver, error) {
	if cfg.FrequencyMHz < 2360 || cfg.FrequencyMHz > 2500 {
		return nil, ErrInvalidConfig
	}
	if cfg.BaseLenBytes < 2 || cfg.BaseLenBytes > 4 {
		cfg.BaseLenBytes = 4
	}
	if cfg.MaxPayloadLen == 0 {
		cfg.MaxPayloadLen = 64
	}
	return &RawTransceiver{cfg: cfg}, nil
}

// Open claims NRF_RADIO for ProtoProprietary.
func (r *RawTransceiver) Open() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.opened {
		return nil
	}
	if err := radio.Acquire(radio.ProtoProprietary); err != nil {
		return ErrRadioBusy
	}
	r.configureLocked()
	r.opened = true
	return nil
}

// Close releases NRF_RADIO.
func (r *RawTransceiver) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.opened {
		return
	}
	radio.Release(radio.ProtoProprietary)
	r.opened = false
}

func (r *RawTransceiver) configureLocked() {
	radio.Disable()
	radio.SetFastRampUp(true)
	hw := regRadio.Radio
	if r.cfg.Bitrate == Bitrate2Mbps {
		hw.Mode.Store(uint32(radio.ModeNrf2Mbit))
	} else {
		hw.Mode.Store(uint32(radio.ModeNrf1Mbit))
	}
	hw.Txpower.Store(uint32(mapTxPower(r.cfg.TxPowerdBm)))
	_ = radio.SetFrequencyMHz(r.cfg.FrequencyMHz)

	if r.cfg.StaticLen > 0 {
		hw.Pcnf0.Store(0)
	} else {
		hw.Pcnf0.Store(8) // 8-bit LENGTH field
	}

	var pcnf1 uint32
	if r.cfg.StaticLen > 0 {
		pcnf1 = uint32(r.cfg.StaticLen) | (uint32(r.cfg.StaticLen) << 8)
	} else {
		pcnf1 = uint32(r.cfg.MaxPayloadLen)
	}
	pcnf1 |= uint32(r.cfg.BaseLenBytes) << 16
	if r.cfg.BigEndian {
		pcnf1 |= 1 << 24
	}
	if r.cfg.Whitening {
		pcnf1 |= 1 << 25
		hw.Datawhiteiv.Store(uint32(r.cfg.WhiteIV) & 0x3F)
	}
	hw.Pcnf1.Store(pcnf1)
	hw.Base0.Store(r.cfg.Base0)
	hw.Prefix0.Store(uint32(r.cfg.Prefix0))
	hw.Txaddress.Store(0)
	hw.Rxaddresses.Store(1)

	if r.cfg.CRC == CRCOff {
		hw.Crccnf.Store(0)
	} else {
		hw.Crccnf.Store(uint32(r.cfg.CRC))
		poly := r.cfg.CRCPoly
		if poly == 0 {
			poly = 0x11021
		}
		hw.Crcpoly.Store(poly)
		hw.Crcinit.Store(r.cfg.CRCInit)
	}
}

// Transmit sends a single custom 2.4 GHz proprietary packet.
func (r *RawTransceiver) Transmit(payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.opened {
		if err := radio.Acquire(radio.ProtoProprietary); err != nil {
			return ErrRadioBusy
		}
		r.opened = true
	}
	r.configureLocked()

	if r.cfg.StaticLen > 0 {
		if len(payload) != int(r.cfg.StaticLen) {
			return ErrInvalidPayload
		}
		copy(r.dmaBuf[:len(payload)], payload)
	} else {
		if len(payload) > int(r.cfg.MaxPayloadLen) {
			return ErrInvalidPayload
		}
		r.dmaBuf[0] = byte(len(payload))
		copy(r.dmaBuf[1:1+len(payload)], payload)
	}
	return radio.TransmitPacket(unsafe.Pointer(&r.dmaBuf[0]), 5_000)
}

// Receive listens for a single custom 2.4 GHz proprietary packet for up to timeout.
func (r *RawTransceiver) Receive(timeout time.Duration) (payload []byte, rssi int8, err error) {
	if timeout <= 0 {
		timeout = 20 * time.Millisecond
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.opened {
		if err := radio.Acquire(radio.ProtoProprietary); err != nil {
			return nil, 0, ErrRadioBusy
		}
		r.opened = true
	}
	r.configureLocked()

	rssi, crcOK, err := radio.ReceivePacket(unsafe.Pointer(&r.dmaBuf[0]), uint32(timeout/time.Microsecond))
	if err != nil {
		return nil, 0, ErrTimeout
	}
	if r.cfg.CRC != CRCOff && !crcOK {
		return nil, rssi, ErrTimeout
	}
	if r.cfg.StaticLen > 0 {
		n := int(r.cfg.StaticLen)
		out := make([]byte, n)
		copy(out, r.dmaBuf[:n])
		return out, rssi, nil
	}
	n := int(r.dmaBuf[0])
	if n > int(r.cfg.MaxPayloadLen) {
		n = int(r.cfg.MaxPayloadLen)
	}
	out := make([]byte, n)
	copy(out, r.dmaBuf[1:1+n])
	return out, rssi, nil
}
