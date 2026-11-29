package cryptoauth

import (
	"sync"
	"time"

	"pkg.si-go.dev/chip/core/hal/crc"
)

const (
	// CommandHeaderSize is count + opcode + param1 + param2.
	CommandHeaderSize = 5
	// CRCSize is the size of the packet CRC.
	CRCSize = 2
	// MinCommandSize is a command packet without data.
	MinCommandSize = CommandHeaderSize + CRCSize
	// MaxPacketSize bounds command and response packets of classic devices.
	MaxPacketSize = 4*36 + MinCommandSize // 151 bytes (largest Write/Verify).

	// StatusPacketSize is the size of a status-only response.
	StatusPacketSize = 4

	defaultRetries      = 3
	defaultPollInitial  = 1 * time.Millisecond
	defaultPollInterval = 2 * time.Millisecond
	defaultPollMargin   = 50 * time.Millisecond
	defaultPollLimit    = 2500 * time.Millisecond
)

type deviceState uint8

const (
	stateUnknown deviceState = iota
	stateActive
	stateIdle
	stateSleep
)

// Command is a single device command.
type Command struct {
	Opcode Opcode
	Param1 uint8
	Param2 uint16
	Data   []byte
}

// Device executes commands on one CryptoAuthentication part over transport
// type T, computing packet CRCs with C. It is generic over both so bus
// accesses and CRC calculations are direct calls, which lets a hardware CRC
// unit replace the software CRC at no dispatch cost.
// It is safe for concurrent use; use Do to run a sequence of commands
// atomically (for example a Nonce followed by a Sign that depends on
// TempKey).
type Device[T Transport, C crc.CRC] struct {
	transport    T
	crc          C
	devType      DeviceType
	clockDivider uint8
	state        deviceState
	retries      int

	mutex sync.Mutex
	buf   [MaxPacketSize]byte
}

// NewDevice returns a Device for a part of type devType reached through t.
// c computes packet CRCs; it must implement CRCParams (use SoftwareCRC, or a
// hardware CRC unit configured with CRCParams). It returns ErrBadCRC if c
// computes a different algorithm.
func NewDevice[T Transport, C crc.CRC](t T, c C, devType DeviceType) (*Device[T, C], error) {
	if err := checkCRCImpl(c); err != nil {
		return nil, err
	}
	return &Device[T, C]{
		transport: t,
		crc:       c,
		devType:   devType,
		retries:   defaultRetries,
	}, nil
}

// Type returns the device type.
func (d *Device[T, C]) Type() DeviceType { return d.devType }

// SetClockDivider records the ATECC608 ChipMode clock divider, which selects
// the execution time table.
func (d *Device[T, C]) SetClockDivider(div uint8) {
	d.mutex.Lock()
	d.clockDivider = div & ClockDividerMask
	d.mutex.Unlock()
}

// Session gives exclusive access to the device for a sequence of commands.
// TempKey and other volatile state survive between commands of a session
// because the device is idled, not put to sleep, after each command.
type Session[T Transport, C crc.CRC] struct {
	d *Device[T, C]
}

// Execute runs cmd and copies the response payload (without count and CRC)
// into resp. It returns the payload length. For status-only responses the
// payload is the single status byte. A nil resp discards the payload.
func (s Session[T, C]) Execute(cmd Command, resp []byte) (int, error) {
	return s.d.execute(cmd, resp)
}

// Type returns the device type.
func (s Session[T, C]) Type() DeviceType { return s.d.devType }

// Sleep puts the device to sleep, clearing its volatile state.
func (s Session[T, C]) Sleep() error { return s.d.sleep() }

// Do runs fn with exclusive access to the device.
func (d *Device[T, C]) Do(fn func(s Session[T, C]) error) error {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return fn(Session[T, C]{d: d})
}

// Execute runs a single command. See Session.Execute.
func (d *Device[T, C]) Execute(cmd Command, resp []byte) (int, error) {
	d.mutex.Lock()
	n, err := d.execute(cmd, resp)
	d.mutex.Unlock()
	return n, err
}

// Wake wakes the device.
func (d *Device[T, C]) Wake() error {
	d.mutex.Lock()
	err := d.wake()
	d.mutex.Unlock()
	return err
}

// Idle idles the device (volatile state is kept). An idle or sleeping device
// only responds to a wake pulse, so the device is woken first if needed.
func (d *Device[T, C]) Idle() error {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.state == stateIdle {
		return nil
	}
	if d.state != stateActive {
		if err := d.wake(); err != nil {
			return err
		}
	}
	if err := d.transport.Idle(); err != nil {
		d.state = stateUnknown
		return err
	}
	d.state = stateIdle
	return nil
}

// Sleep puts the device to sleep (volatile state is lost).
func (d *Device[T, C]) Sleep() error {
	d.mutex.Lock()
	err := d.sleep()
	d.mutex.Unlock()
	return err
}

func (d *Device[T, C]) sleep() error {
	if d.state == stateSleep {
		return nil
	}
	// An idle device ignores everything but a wake pulse.
	if d.state != stateActive {
		if err := d.wake(); err != nil {
			return err
		}
	}
	if err := d.transport.Sleep(); err != nil {
		d.state = stateUnknown
		return err
	}
	d.state = stateSleep
	return nil
}

func (d *Device[T, C]) wake() error {
	if err := d.transport.Wake(); err != nil {
		d.state = stateUnknown
		return err
	}
	d.state = stateActive
	return nil
}

// BuildPacket writes the command packet for cmd into buf (which must hold
// MinCommandSize+len(cmd.Data) bytes) and returns the packet. c must compute
// CRCParams.
func BuildPacket[C crc.CRC](c C, buf []byte, cmd Command) ([]byte, error) {
	n := MinCommandSize + len(cmd.Data)
	if n > MaxPacketSize || len(buf) < n {
		return nil, ErrBadParam
	}
	p := buf[:n]
	p[0] = byte(n)
	p[1] = byte(cmd.Opcode)
	p[2] = cmd.Param1
	p[3] = byte(cmd.Param2)
	p[4] = byte(cmd.Param2 >> 8)
	copy(p[CommandHeaderSize:], cmd.Data)
	v := c.Checksum(p[:n-CRCSize])
	p[n-2] = byte(v)
	p[n-1] = byte(v >> 8)
	return p, nil
}

// CheckResponse validates a response packet (length, CRC and status) and
// returns its payload. c must compute CRCParams.
func CheckResponse[C crc.CRC](c C, p []byte) ([]byte, error) {
	if len(p) < StatusPacketSize || int(p[0]) != len(p) {
		return nil, ErrRxFail
	}
	v := c.Checksum(p[:len(p)-CRCSize])
	if byte(v) != p[len(p)-2] || byte(v>>8) != p[len(p)-1] {
		return nil, ErrRxCRC
	}
	payload := p[1 : len(p)-CRCSize]
	if len(p) == StatusPacketSize && payload[0] != byte(StatusSuccess) {
		return payload, Status(payload[0])
	}
	return payload, nil
}

func (d *Device[T, C]) execute(cmd Command, resp []byte) (n int, err error) {
	execTime, ok := ExecutionTime(d.devType, d.clockDivider, cmd.Opcode)
	if !ok {
		return 0, ErrUnsupported
	}

	defer func() {
		if !d.devType.IsCA2() {
			if idleErr := d.transport.Idle(); idleErr == nil {
				d.state = stateIdle
			} else {
				d.state = stateUnknown
				if err == nil {
					err = idleErr
				}
			}
		}
	}()

	packet, err := BuildPacket(d.crc, d.buf[:], cmd)
	if err != nil {
		return 0, err
	}

	// Send, waking the device first if needed. A failed send is retried after
	// a fresh wake: the device may have gone to sleep (watchdog).
	for attempt := 0; ; attempt++ {
		if d.state != stateActive {
			if err = d.wake(); err != nil {
				if attempt >= d.retries {
					return 0, err
				}
				continue
			}
		}
		if err = d.transport.Send(packet); err == nil {
			break
		}
		d.state = stateUnknown
		if attempt >= d.retries {
			return 0, err
		}
	}

	// Poll for the response (the device NACKs while busy), giving up once
	// the maximum execution time plus a margin has passed. This matches
	// cryptoauthlib's default polling mode.
	limit := execTime + defaultPollMargin
	if limit < defaultPollLimit {
		limit = defaultPollLimit
	}
	deadline := time.Now().Add(limit)
	time.Sleep(defaultPollInitial)

	var rxLen int
	for {
		rxLen, err = d.transport.Receive(d.buf[:])
		if err == nil {
			break
		}
		if err != ErrNoResponse || time.Now().After(deadline) {
			if err == ErrNoResponse {
				err = ErrTimeout
			}
			return 0, err
		}
		time.Sleep(defaultPollInterval)
	}

	payload, err := CheckResponse(d.crc, d.buf[:rxLen])
	if err != nil {
		return copy(resp, payload), err
	}
	// A nil resp discards the payload (commands whose only result is the
	// status). Otherwise the caller's buffer must hold the whole payload.
	if resp != nil && len(payload) > len(resp) {
		return copy(resp, payload), ErrSmallBuffer
	}
	return copy(resp, payload), nil
}
