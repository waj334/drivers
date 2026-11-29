// Package cryptoauth is the device-independent core of the Microchip
// CryptoAuthentication drivers, ported from Microchip's cryptoauthlib.
//
// It implements the command protocol shared by the "classic" CryptoAuth
// family (ATSHA204A, ATSHA206A, ATECC108A, ATECC508A and ATECC608A/B/C): packet
// framing and CRC, device status decoding, per-device command execution
// times, the wake/command/poll/receive/idle execution cycle, and zone
// addressing.
//
// Layering:
//
//   - A Transport moves bytes to and from the device (see the i2c
//     subpackage). Other transports, such as single-wire (SWI), implement the
//     same interface.
//   - Device executes Commands over a Transport for a given DeviceType.
//   - Device packages (for example atecc608) build typed APIs on Device and
//     expose only the commands their part supports.
//
// Adding a device of the classic family means adding a package that wraps
// Device with the right DeviceType; execution times for all classic devices are
// already in this package. The second-generation parts (ECC204, TA010,
// SHA10x) differ in their I/O sequence (no word-address write before a read and
// no idle); Device already honors DeviceType.IsCA2 for that. The TA100 uses an
// unrelated protocol and only shares the Transport.
package cryptoauth
