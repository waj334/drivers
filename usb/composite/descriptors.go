package composite

import "unsafe"

const (
	descDevice          uint8 = 0x01
	descConfiguration   uint8 = 0x02
	descString          uint8 = 0x03
	descInterface       uint8 = 0x04
	descEndpoint        uint8 = 0x05
	descDeviceQualifier uint8 = 0x06
	descOtherSpeed      uint8 = 0x07
	descIAD             uint8 = 0x0B
	descBOS             uint8 = 0x0F
	descDeviceCap       uint8 = 0x10

	configHdrLen     = 9
	MaxConfigDescLen = 512
	MaxMSOS20DescLen = 512
	bosTotalLen      = 33

	msos20SetHeaderDescriptor    uint16 = 0x0000
	msos20SubsetHeaderFunction   uint16 = 0x0002
	msos20FeatureCompatibleID    uint16 = 0x0003
	msos20FeatureRegProperty     uint16 = 0x0004
	msos20RegMultiSZ             uint16 = 0x0007
	msos20VendorDescriptorIndex  uint16 = 0x0007
	msos20WindowsVersionWin81Hex uint32 = 0x06030000
)

var (
	langIDDescriptor = [4]byte{4, descString, 0x09, 0x04}

	// Microsoft OS 2.0 Platform Capability UUID: {D8DD60DF-4589-4CC7-9CD2-659D9E648A9F}
	msos20PlatformUUID = [16]byte{
		0xDF, 0x60, 0xDD, 0xD8,
		0x89, 0x45,
		0xC7, 0x4C,
		0x9C, 0xD2,
		0x65, 0x9D, 0x9E, 0x64, 0x8A, 0x9F,
	}
)

const propNameDeviceInterfaceGUIDs = "DeviceInterfaceGUIDs"

// DescWriter appends USB descriptor bytes into a fixed buffer without heap
// allocations, suitable for interrupt-level descriptor generation.
type DescWriter struct {
	b []byte
	n int
}

// Reset binds w to dst starting at offset 0.
func (w *DescWriter) Reset(dst []byte) {
	w.b = dst
	w.n = 0
}

// Len returns the number of bytes written so far.
func (w *DescWriter) Len() int { return w.n }

// Bytes returns the written prefix of the backing buffer.
func (w *DescWriter) Bytes() []byte { return w.b[:w.n] }

// WriteByte appends a single byte.
func (w *DescWriter) WriteByte(v byte) {
	w.b[w.n] = v
	w.n++
}

// WriteBytes appends all bytes from src.
func (w *DescWriter) WriteBytes(src []byte) {
	w.n += copy(w.b[w.n:], src)
}

// PutU16LE appends a 16-bit unsigned integer in USB little-endian order.
func (w *DescWriter) PutU16LE(v uint16) {
	w.WriteByte(byte(v))
	w.WriteByte(byte(v >> 8))
}

// PutU32LE appends a 32-bit unsigned integer in USB little-endian order.
func (w *DescWriter) PutU32LE(v uint32) {
	w.WriteByte(byte(v))
	w.WriteByte(byte(v >> 8))
	w.WriteByte(byte(v >> 16))
	w.WriteByte(byte(v >> 24))
}

// Put4 appends 4 bytes without slice allocation.
func (w *DescWriter) Put4(a, b, c, d byte) {
	w.WriteByte(a)
	w.WriteByte(b)
	w.WriteByte(c)
	w.WriteByte(d)
}

// Put5 appends 5 bytes without slice allocation.
func (w *DescWriter) Put5(a, b, c, d, e byte) {
	w.Put4(a, b, c, d)
	w.WriteByte(e)
}

// Put7 appends 7 bytes without slice allocation.
func (w *DescWriter) Put7(a, b, c, d, e, f, g byte) {
	w.Put5(a, b, c, d, e)
	w.WriteByte(f)
	w.WriteByte(g)
}

// Put8 appends 8 bytes without slice allocation.
func (w *DescWriter) Put8(a, b, c, d, e, f, g, h byte) {
	w.Put7(a, b, c, d, e, f, g)
	w.WriteByte(h)
}

// Put9 appends 9 bytes without slice allocation.
func (w *DescWriter) Put9(a, b, c, d, e, f, g, h, i byte) {
	w.Put8(a, b, c, d, e, f, g, h)
	w.WriteByte(i)
}

func writeDeviceDescriptor(dst *[68]byte, descType uint8, cfg DeviceConfig, hasWinUSB bool) []byte {
	b := dst[:18]
	b[1] = descType
	if hasWinUSB {
		b[2] = 0x01
		b[3] = 0x02 // USB 2.01 (enables BOS + MS OS 2.0 enumeration)
	} else {
		b[2] = 0x00
		b[3] = 0x02 // USB 2.00
	}
	b[4] = 0xEF // Miscellaneous Device Class
	b[5] = 0x02 // Common Class
	b[6] = 0x01 // Interface Association Descriptor
	b[7] = 64   // bMaxPacketSize0
	if descType == descDeviceQualifier {
		b[0] = 10
		b[8] = 1 // bNumConfigurations at the other speed
		b[9] = 0
		return b[:10]
	}
	bcdDev := cfg.BCDDevice
	if bcdDev == 0 {
		bcdDev = 0x0100
	}
	b[0] = 18
	b[8] = byte(cfg.VendorID)
	b[9] = byte(cfg.VendorID >> 8)
	b[10] = byte(cfg.ProductID)
	b[11] = byte(cfg.ProductID >> 8)
	b[12] = byte(bcdDev)
	b[13] = byte(bcdDev >> 8)
	b[14] = 1 // Manufacturer string index
	b[15] = 2 // Product string index
	b[16] = 3 // SerialNumber string index
	b[17] = 1 // bNumConfigurations
	return b
}

func writeBOSDescriptor(dst *[68]byte, msos20TotalLen uint16, vendorCode uint8) []byte {
	var w DescWriter
	w.Reset(dst[:bosTotalLen])
	// BOS Header (5 bytes)
	w.Put5(5, descBOS, byte(bosTotalLen), byte(bosTotalLen>>8), 1)
	// MS OS 2.0 Platform Capability Descriptor (28 bytes)
	w.Put4(28, descDeviceCap, 0x05, 0x00)
	w.WriteBytes(msos20PlatformUUID[:])
	w.PutU32LE(msos20WindowsVersionWin81Hex)
	w.PutU16LE(msos20TotalLen)
	w.WriteByte(vendorCode)
	w.WriteByte(0x00) // bAltEnumCode
	return w.Bytes()
}

func buildMSOS20Set(dst *[MaxMSOS20DescLen]byte, s *allocState) uint16 {
	if !s.hasWinUSB {
		return 0
	}
	var w DescWriter
	w.Reset(dst[:])

	// MS_OS_20_SET_HEADER_DESCRIPTOR (10 bytes; patch wTotalLength at [8..9] at end).
	w.PutU16LE(10)
	w.PutU16LE(msos20SetHeaderDescriptor)
	w.PutU32LE(msos20WindowsVersionWin81Hex)
	w.PutU16LE(0)

	compositeMode := s.nextIface > 1

	for iface := uint8(0); iface < s.nextIface; iface++ {
		entry := s.winUSB[iface]
		if !entry.enabled {
			continue
		}

		subsetStart := w.Len()
		if compositeMode {
			// MS_OS_20_SUBSET_HEADER_FUNCTION (8 bytes; patch wSubsetLength at +6).
			w.PutU16LE(8)
			w.PutU16LE(msos20SubsetHeaderFunction)
			w.WriteByte(iface)
			w.WriteByte(0)
			w.PutU16LE(0)
		}

		// MS_OS_20_FEATURE_COMPATIBLE_ID (20 bytes): "WINUSB\0\0"
		w.PutU16LE(20)
		w.PutU16LE(msos20FeatureCompatibleID)
		w.Put8('W', 'I', 'N', 'U', 'S', 'B', 0, 0)
		w.Put8(0, 0, 0, 0, 0, 0, 0, 0)

		// Optional MS_OS_20_FEATURE_REG_PROPERTY: REG_MULTI_SZ "DeviceInterfaceGUIDs"
		if entry.guid != "" {
			nameBytes := uint16((len(propNameDeviceInterfaceGUIDs) + 1) * 2) // 42
			dataBytes := uint16((len(entry.guid) + 2) * 2)                   // UTF-16LE + double NUL
			featLen := uint16(10) + nameBytes + dataBytes
			w.PutU16LE(featLen)
			w.PutU16LE(msos20FeatureRegProperty)
			w.PutU16LE(msos20RegMultiSZ)
			w.PutU16LE(nameBytes)
			for i := 0; i < len(propNameDeviceInterfaceGUIDs); i++ {
				w.WriteByte(propNameDeviceInterfaceGUIDs[i])
				w.WriteByte(0)
			}
			w.PutU16LE(0) // NUL terminator for PropertyName
			w.PutU16LE(dataBytes)
			for i := 0; i < len(entry.guid); i++ {
				w.WriteByte(entry.guid[i])
				w.WriteByte(0)
			}
			w.PutU16LE(0) // First NUL
			w.PutU16LE(0) // Second NUL (REG_MULTI_SZ list terminator)
		}

		if compositeMode {
			subsetLen := uint16(w.Len() - subsetStart)
			dst[subsetStart+6] = byte(subsetLen)
			dst[subsetStart+7] = byte(subsetLen >> 8)
		}
	}

	totalLen := uint16(w.Len())
	dst[8] = byte(totalLen)
	dst[9] = byte(totalLen >> 8)
	return totalLen
}

func utf16StringDesc(s string, dst *[68]byte) []byte {
	n := len(s)
	if n > 32 {
		n = 32
	}
	total := 2 + n*2
	dst[0] = byte(total)
	dst[1] = descString
	for i := 0; i < n; i++ {
		dst[2+i*2] = s[i]
		dst[2+i*2+1] = 0
	}
	return dst[:total]
}

func utf16StringDescBytes(ascii []byte, dst *[68]byte) []byte {
	if len(ascii) == 0 {
		return utf16StringDesc("", dst)
	}
	return utf16StringDesc(unsafe.String(unsafe.SliceData(ascii), len(ascii)), dst)
}
