package cryptoauth

// Transport moves command and response packets between the host and a
// CryptoAuthentication device.
//
// Packets are the device's native framing: count byte, payload, CRC-16. The
// transport adds whatever bus-specific framing it needs (for example the I2C
// word address).
type Transport interface {
	// Wake wakes the device and checks the wake token. It returns
	// StatusSelfTestError if the device reports a self-test failure.
	Wake() error

	// Idle puts the device into the idle state. TempKey and other volatile
	// state are retained.
	Idle() error

	// Sleep puts the device into the low-power sleep state. Volatile state is
	// lost.
	Sleep() error

	// Send transmits a command packet.
	Send(packet []byte) error

	// Receive reads a response packet into buf and returns its length. It
	// returns ErrNoResponse while the device is still executing a command so
	// the caller can poll.
	Receive(buf []byte) (int, error)
}

// Wake token returned by classic devices after a successful wake pulse.
var wakeTokenOK = [4]byte{0x04, 0x11, 0x33, 0x43}

// wakeTokenSelfTestUpstream is the self-test failure token as written in
// cryptoauthlib. Its CRC does not match its first two bytes (the CRC of 04 07
// is C2 40), so CheckWakeToken also accepts any CRC-valid status packet
// carrying StatusSelfTestError.
var wakeTokenSelfTestUpstream = [4]byte{0x04, 0x07, 0xC4, 0x40}

// CheckWakeToken validates the 4 bytes read after a wake pulse. Transports
// use it to implement Wake.
func CheckWakeToken(token []byte) error {
	if len(token) != 4 {
		return ErrWakeFailed
	}
	var t [4]byte
	copy(t[:], token)
	if t == wakeTokenOK {
		return nil
	}
	if t == wakeTokenSelfTestUpstream {
		return StatusSelfTestError
	}
	if c := CRC16(t[:2]); t[0] == 0x04 && t[1] == byte(StatusSelfTestError) && c[0] == t[2] && c[1] == t[3] {
		return StatusSelfTestError
	}
	return ErrWakeFailed
}
