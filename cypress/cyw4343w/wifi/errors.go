package wifi

const (
	errInvalidCommand         _error = "invalid command"
	errInvalidFirmwareImage   _error = "invalid firmware image"
	errInvalidNvramImage      _error = "invalid nvram image"
	errInvalidClmImage        _error = "invalid clm image"
	errFirmwareDownloadFailed _error = "firmware download failed"
	errCoreIsNotUp            _error = "core is not up"
	errTimeout                _error = "timeout"
	errPassphraseTooLong      _error = "passphrase exceeds 64 bytes"
	errSSIDTooLong            _error = "SSID exceeds 32 bytes"
	errPoolExhausted          _error = "pool exhausted"
	errFirmwareHalted         _error = "firmware halted"
	errBusNotResponding       _error = "gSPI bus not responding (no 0xFEEDBEAD)"
)

// Exported errors returned by the WLAN API.
const (
	ErrTimeout             _error = "wifi: timeout"
	ErrBadArgument         _error = "wifi: bad argument"
	ErrInvalidSSID         _error = "wifi: SSID must be 1 to 32 bytes"
	ErrInvalidKey          _error = "wifi: invalid security key length"
	ErrUnsupportedSecurity _error = "wifi: security type not supported"
	ErrWEPNotAllowed       _error = "wifi: WEP is not supported"
	ErrNetworkNotFound     _error = "wifi: network not found"
	ErrNotAuthenticated    _error = "wifi: authentication failed"
	ErrNotKeyed            _error = "wifi: key exchange did not complete"
	ErrEapolM1Timeout      _error = "wifi: timed out waiting for EAPOL M1"
	ErrEapolM3Timeout      _error = "wifi: timed out waiting for EAPOL M3 (wrong passphrase?)"
	ErrEapolG1Timeout      _error = "wifi: timed out waiting for EAPOL group key"
	ErrEapolFailure        _error = "wifi: EAPOL key exchange failed"
	ErrJoinFailed          _error = "wifi: join failed"
	ErrJoinInProgress      _error = "wifi: join in progress"
	ErrNotConnected        _error = "wifi: interface is not connected"
	ErrNotUp               _error = "wifi: interface is not up"
	ErrAPAlreadyUp         _error = "wifi: access point already up"
	ErrAPSTADisabled       _error = "wifi: soft AP requires APSTA mode (StartOptions.DisableAPSTA must be false)"
	ErrScanInProgress      _error = "wifi: scan already in progress"
	ErrScanAborted         _error = "wifi: scan aborted"
	ErrNotMulticast        _error = "wifi: address is not a multicast address"
	ErrNotRegistered       _error = "wifi: address is not registered"
	ErrMulticastListFull   _error = "wifi: multicast list is full"
	ErrFlowControlled      _error = "wifi: transmit flow controlled by firmware"
	ErrWatcherExhausted    _error = "wifi: no free event watcher slots"
)

type _error string

func (e _error) Error() string {
	return string(e)
}

// Firmware (BCME) status codes returned in failed IOCTL responses.
const (
	StatusError          int32 = -1
	StatusBadArgument    int32 = -2
	StatusBadOption      int32 = -3
	StatusNotUp          int32 = -4
	StatusNotDown        int32 = -5
	StatusNotAP          int32 = -6
	StatusNotSTA         int32 = -7
	StatusBufferTooShort int32 = -14
	StatusBusy           int32 = -16
	StatusNotAssociated  int32 = -17
	StatusBadSSIDLength  int32 = -18
	StatusBadChannel     int32 = -20
	StatusUnsupported    int32 = -23
	StatusBadLength      int32 = -24
	StatusNotReady       int32 = -25
	StatusNoMemory       int32 = -27
	StatusAssociated     int32 = -28
	StatusNotFound       int32 = -30
)

// IoctlError is returned when the firmware rejects an IOCTL or IOVAR.
type IoctlError struct {
	Command uint32
	Name    string // IOVAR name, empty for plain IOCTLs.
	Status  int32  // Firmware (BCME) status code.
}

func (e *IoctlError) Error() string {
	var buf [128]byte
	n := 0
	if e.Name != "" {
		n = dbgPutStr(buf[:], n, "wifi: iovar \"")
		n = dbgPutStr(buf[:], n, e.Name)
		n = dbgPutStr(buf[:], n, "\" failed: status ")
	} else {
		n = dbgPutStr(buf[:], n, "wifi: ioctl ")
		n = dbgPutUint(buf[:], n, e.Command)
		n = dbgPutStr(buf[:], n, " failed: status ")
	}
	st := e.Status
	if st < 0 {
		if n < len(buf) {
			buf[n] = '-'
			n++
		}
		n = dbgPutUint(buf[:], n, uint32(-st))
	} else {
		n = dbgPutUint(buf[:], n, uint32(st))
	}
	return string(buf[:n])
}

// ioctlStatus returns the firmware status carried by err, or 0 when err is not
// an IoctlError.
func ioctlStatus(err error) int32 {
	if e, ok := err.(*IoctlError); ok {
		return e.Status
	}
	return 0
}

// IsUnsupported reports whether err is a firmware "unsupported" IOCTL error.
func IsUnsupported(err error) bool {
	return ioctlStatus(err) == StatusUnsupported
}

// IsNotFound reports whether err is a firmware "not found" IOCTL error.
func IsNotFound(err error) bool {
	return ioctlStatus(err) == StatusNotFound
}
