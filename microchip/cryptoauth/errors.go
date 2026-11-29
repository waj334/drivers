package cryptoauth

// Error is a driver error.
type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrBadParam      Error = "cryptoauth: bad parameter"
	ErrUnsupported   Error = "cryptoauth: command not supported by this device"
	ErrNoResponse    Error = "cryptoauth: device did not respond"
	ErrWakeFailed    Error = "cryptoauth: wake failed"
	ErrRxCRC         Error = "cryptoauth: CRC error in device response"
	ErrRxFail        Error = "cryptoauth: malformed device response"
	ErrSmallBuffer   Error = "cryptoauth: response does not fit the buffer"
	ErrTimeout       Error = "cryptoauth: timed out waiting for the device"
	ErrNoClockChange Error = "cryptoauth: bus clock could not be lowered for wake"
	ErrWrongDevice   Error = "cryptoauth: unexpected device revision"
	ErrNotLocked     Error = "cryptoauth: required zone is not locked"
	ErrLocked        Error = "cryptoauth: zone is locked"
	ErrBadCRC        Error = "cryptoauth: CRC implementation does not compute the CryptoAuth CRC-16"
)

// Status is a status code returned by the device in a 4-byte status packet.
type Status uint8

const (
	StatusSuccess          Status = 0x00
	StatusCheckMacVerify   Status = 0x01 // CheckMac or Verify miscompare.
	StatusParseError       Status = 0x03 // Illegal length, opcode or parameter.
	StatusECCFault         Status = 0x05 // Computation error during ECC processing.
	StatusSelfTestError    Status = 0x07 // Device is in self-test failure mode.
	StatusHealthTestError  Status = 0x08 // Random number generator health test failed.
	StatusExecutionError   Status = 0x0F // Command cannot be executed in the current state.
	StatusWakeToken        Status = 0x11 // Device woke up (wake token, not an error).
	StatusWatchdogExpiring Status = 0xEE // Insufficient time left before the watchdog expires.
	StatusCRCError         Status = 0xFF // Command not received correctly.
)

func (s Status) Error() string {
	switch s {
	case StatusSuccess:
		return "cryptoauth: success"
	case StatusCheckMacVerify:
		return "cryptoauth: checkmac/verify miscompare"
	case StatusParseError:
		return "cryptoauth: device rejected command (parse error)"
	case StatusECCFault:
		return "cryptoauth: ECC computation fault"
	case StatusSelfTestError:
		return "cryptoauth: device is in self-test failure mode"
	case StatusHealthTestError:
		return "cryptoauth: random number generator health test failed"
	case StatusExecutionError:
		return "cryptoauth: device cannot execute the command in its current state"
	case StatusWakeToken:
		return "cryptoauth: unexpected wake token"
	case StatusWatchdogExpiring:
		return "cryptoauth: watchdog about to expire"
	case StatusCRCError:
		return "cryptoauth: device received a corrupted command"
	default:
		return "cryptoauth: unknown device status"
	}
}

// IsVerifyFailure reports whether err is a CheckMac/Verify miscompare, which
// signature and MAC verification report as "not verified" rather than as an
// error.
func IsVerifyFailure(err error) bool {
	s, ok := err.(Status)
	return ok && s == StatusCheckMacVerify
}
