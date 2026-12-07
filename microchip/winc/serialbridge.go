package winc

import (
	"cache"
	"encoding/binary"

	"pkg.si-go.dev/chip/core/hal/pin"
	"pkg.si-go.dev/chip/core/hal/uart"
)

type bridgeState uint8

const (
	bridgeWaitOpCode bridgeState = iota + 1
	bridgeWaitHeader
	bridgeWaitPayload
	bridgeProcessCommand
)

const (
	bridgeBufferSize = 2048
	bridgeHeaderSize = 12

	bridgeRespNack    byte = 0x5A
	bridgeRespIDVarBr byte = 0x5B
	bridgeRespAck     byte = 0xAC

	bridgeOpHandshake byte = 0x12
	bridgeOpCommand   byte = 0xA5
)

const (
	bridgeCmdReadReg uint8 = iota
	bridgeCmdWriteReg
	bridgeCmdReadBlock
	bridgeCmdWriteBlock
	bridgeCmdReconfigure
)

// SerialBridge bridges a host UART/USB-CDC stream to the WINC SPI bus in
// download mode for flashing firmware and TLS certificates without heap allocation.
type SerialBridge[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps, SerialT uart.UART] struct {
	drv    *Device[SPIT, PinT, CacheT]
	serial SerialT
	state  bridgeState

	cmdType       uint8
	cmdSize       uint16
	cmdAddr       uint32
	cmdVal        uint32
	payloadLength uint16

	bufLen int
	buf    [bridgeBufferSize]byte
	one    [1]byte
	regBuf [4]byte
}

// Init initializes b in place and places drv into download mode.
func (b *SerialBridge[SPIT, PinT, CacheT, SerialT]) Init(
	serial SerialT,
	drv *Device[SPIT, PinT, CacheT],
) error {
	if err := drv.InitDownload(); err != nil {
		return err
	}
	b.drv = drv
	b.serial = serial
	b.state = bridgeWaitOpCode
	b.bufLen = 0
	return nil
}

// NewSerialBridge creates a SerialBridge and places drv into download mode.
func NewSerialBridge[SPIT SPI, PinT pin.Pin[PinT], CacheT cache.CacheOps, SerialT uart.UART](
	serial SerialT,
	drv *Device[SPIT, PinT, CacheT],
) (*SerialBridge[SPIT, PinT, CacheT, SerialT], error) {
	b := new(SerialBridge[SPIT, PinT, CacheT, SerialT])
	if err := b.Init(serial, drv); err != nil {
		return nil, err
	}
	return b, nil
}

// Process advances the serial flashing protocol state machine by one step.
func (b *SerialBridge[SPIT, PinT, CacheT, SerialT]) Process() error {
	switch b.state {
	case bridgeWaitOpCode:
		if b.serial.Buffered() == 0 {
			return nil
		}
		n, err := b.serial.Read(b.one[:])
		if err != nil || n == 0 {
			return nil
		}
		switch b.one[0] {
		case bridgeOpHandshake:
			_ = b.writeByte(bridgeRespIDVarBr)
			b.bufLen = 0
		case bridgeOpCommand:
			b.bufLen = 0
			b.state = bridgeWaitHeader
		}

	case bridgeWaitHeader:
		if b.serial.Buffered() == 0 {
			return nil
		}
		n, _ := b.serial.Read(b.buf[b.bufLen:bridgeHeaderSize])
		b.bufLen += n
		if b.bufLen < bridgeHeaderSize {
			return nil
		}
		if !b.parseHeader(b.buf[:bridgeHeaderSize]) {
			b.bufLen = 0
			b.state = bridgeWaitOpCode
			return nil
		}
		_ = b.writeByte(bridgeRespAck)
		b.bufLen = 0
		if b.payloadLength > 0 {
			b.state = bridgeWaitPayload
		} else {
			b.state = bridgeProcessCommand
		}

	case bridgeWaitPayload:
		target := int(b.payloadLength)
		if b.serial.Buffered() == 0 {
			return nil
		}
		n, _ := b.serial.Read(b.buf[b.bufLen:target])
		b.bufLen += n
		if b.bufLen >= target {
			b.state = bridgeProcessCommand
		}

	case bridgeProcessCommand:
		b.executeCommand()
		b.bufLen = 0
		b.state = bridgeWaitOpCode
	}
	return nil
}

func (b *SerialBridge[SPIT, PinT, CacheT, SerialT]) writeByte(v byte) error {
	b.one[0] = v
	_, err := b.serial.Write(b.one[:])
	return err
}

func (b *SerialBridge[SPIT, PinT, CacheT, SerialT]) parseHeader(header []byte) bool {
	if len(header) != bridgeHeaderSize {
		return false
	}
	var checksum uint8
	for i := 0; i < bridgeHeaderSize; i++ {
		checksum ^= header[i]
	}
	if checksum != 0 {
		return false
	}

	b.cmdType = header[0]
	b.cmdSize = binary.BigEndian.Uint16(header[2:4])
	b.cmdAddr = binary.BigEndian.Uint32(header[4:8])
	b.cmdVal = binary.BigEndian.Uint32(header[8:12])

	if b.cmdType == bridgeCmdWriteBlock {
		if b.cmdSize > bridgeBufferSize {
			return false
		}
		b.payloadLength = b.cmdSize
	} else if b.cmdType == bridgeCmdReadBlock && b.cmdSize > bridgeBufferSize {
		return false
	} else {
		b.payloadLength = 0
	}
	return true
}

func (b *SerialBridge[SPIT, PinT, CacheT, SerialT]) executeCommand() {
	switch b.cmdType {
	case bridgeCmdReadReg:
		val, _ := b.drv.ReadRegister(b.cmdAddr)
		binary.BigEndian.PutUint32(b.regBuf[:], val)
		_, _ = b.serial.Write(b.regBuf[:])

	case bridgeCmdWriteReg:
		_ = b.drv.WriteRegister(b.cmdAddr, b.cmdVal)

	case bridgeCmdReadBlock:
		data := b.buf[:b.cmdSize]
		if err := b.drv.ReadBlock(b.cmdAddr, data); err != nil {
			return
		}
		_, _ = b.serial.Write(data)

	case bridgeCmdWriteBlock:
		payload := b.buf[:b.payloadLength]
		if err := b.drv.WriteBlock(b.cmdAddr, payload); err != nil {
			_ = b.writeByte(bridgeRespNack)
			return
		}
		_ = b.writeByte(bridgeRespAck)
		_, _ = b.serial.Write(payload)

	case bridgeCmdReconfigure:
	}
}
