package winc

// Error is a static driver error value that satisfies error without allocating.
type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrNotInitialized      Error = "winc: device not initialized"
	ErrBadArgument         Error = "winc: invalid argument"
	ErrInvalidSSID         Error = "winc: SSID must be 1 to 32 bytes"
	ErrInvalidKey          Error = "winc: invalid security key length"
	ErrUnsupportedSecurity Error = "winc: unsupported security type"
	ErrInvalidPacketSize   Error = "winc: unsupported SPI data packet size"
	ErrNotEthernetMode     Error = "winc: operation requires Ethernet passthrough mode"
	ErrNotNormalMode       Error = "winc: socket operation requires ModeNormal"
	ErrNoFreeSockets       Error = "winc: no free hardware sockets"
	ErrSocketFailed        Error = "winc: socket operation failed"
	ErrPoolExhausted       Error = "winc: buffer pool exhausted"
	ErrMessageTooLong      Error = "winc: HIF message exceeds maximum size"
	ErrChipMemAlloc        Error = "winc: chip failed to allocate DMA buffer"
	ErrChipWakeFailed      Error = "winc: failed to wake chip"
	ErrProtocolFailed      Error = "winc: SPI protocol initialization failed"
	ErrBusFail             Error = "winc: SPI bus transfer failed"
	ErrNoStartHeader       Error = "winc: missing SPI data start token"
	ErrCorruptPacket       Error = "winc: corrupted HIF packet header"
	ErrIncompatibleChip    Error = "winc: unsupported chip ID"
	ErrBootromTimeout      Error = "winc: timed out waiting for bootrom"
	ErrFirmwareTimeout     Error = "winc: timed out waiting for firmware start"
	ErrInterruptInitFailed Error = "winc: failed to enable chip interrupts"
	ErrTimeout             Error = "winc: operation timed out"
	ErrScanInProgress      Error = "winc: scan already in progress"
	ErrScanFailed          Error = "winc: scan failed"
	ErrJoinFailed          Error = "winc: failed to join network"
	ErrAuthFailed          Error = "winc: authentication failed"
	ErrAssocFailed         Error = "winc: association failed"
	ErrJoinInProgress      Error = "winc: connection attempt already in progress"
	ErrNoSavedNetworks     Error = "winc: no saved networks in flash"
	ErrSavedNetNotFound    Error = "winc: saved network not found in scan"
	ErrNotConnected        Error = "winc: station is not connected"
	ErrNotMulticast        Error = "winc: address is not a multicast MAC address"
	ErrNoOTPMAC            Error = "winc: no valid MAC address in OTP memory"
)

// busErrorState encodes the 4-bit error nibble returned in WINC SPI responses.
type busErrorState uint8

const (
	busErrNone           busErrorState = 0x00
	busErrUnsupportedCmd busErrorState = 0x01
	busErrUnexpectedData busErrorState = 0x02
	busErrCmdCRC7        busErrorState = 0x03
	busErrDataCRC        busErrorState = 0x04
	busErrInternal       busErrorState = 0x05
)

var (
	errBusUnsupportedCmd error = Error("winc: spi unsupported command")
	errBusUnexpectedData error = Error("winc: spi unexpected data packet")
	errBusCmdCRC7        error = Error("winc: spi command CRC7 error")
	errBusDataCRC        error = Error("winc: spi data CRC error")
	errBusInternal       error = Error("winc: spi internal chip error")
	errBusDefault        error = ErrBusFail
)

func (e busErrorState) err() error {
	switch e {
	case busErrUnsupportedCmd:
		return errBusUnsupportedCmd
	case busErrUnexpectedData:
		return errBusUnexpectedData
	case busErrCmdCRC7:
		return errBusCmdCRC7
	case busErrDataCRC:
		return errBusDataCRC
	case busErrInternal:
		return errBusInternal
	default:
		return errBusDefault
	}
}
