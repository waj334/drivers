package composite

import (
	corehal "pkg.si-go.dev/chip/core/hal"
)

// Fixed upper bounds for static zero-allocation composite routing tables.
const (
	MaxFunctions  = 8
	MaxInterfaces = 16
	MaxEndpoints  = 16 // EP0..EP15 (fits RP2040/RP2350 16 EPs, STM32H7 9 EPs, Cortex-M 8 EPs)
	MaxStrings    = 20 // String indices 0..19 (4..19 available to functions)

	firstFunctionStringIndex = 4
	defaultVendorCodeMSOS20  = 0x20
)

// Error is a static error constant stored in read-only flash without startup
// heap allocations.
type Error string

func (e Error) Error() string { return string(e) }

const (
	// ErrTooManyFunctions is returned when more than MaxFunctions are registered.
	ErrTooManyFunctions Error = "usb/composite: too many functions"

	// ErrTooManyInterfaces is returned when bInterfaceNumber capacity is exhausted.
	ErrTooManyInterfaces Error = "usb/composite: too many interfaces"

	// ErrOutOfEndpoints is returned when no hardware endpoint satisfies the requested direction(s).
	ErrOutOfEndpoints Error = "usb/composite: out of endpoints"

	// ErrTooManyStrings is returned when the device string table is full.
	ErrTooManyStrings Error = "usb/composite: too many string descriptors"

	// ErrInvalidInterface is returned when SetWinUSB references an unallocated interface.
	ErrInvalidInterface Error = "usb/composite: invalid interface number"

	// ErrAlreadyStarted is returned when Register is called after Start.
	ErrAlreadyStarted Error = "usb/composite: device already started"
)

type winUSBEntry struct {
	enabled bool
	guid    string
}

type allocState struct {
	nextIface  uint8
	maxEP      uint8
	epInUsed   uint16 // bitmask of allocated IN endpoints (bit 0 reserved for EP0)
	epOutUsed  uint16 // bitmask of allocated OUT endpoints (bit 0 reserved for EP0)
	nextStr    uint8  // next free string descriptor index (starts at 4)
	hasWinUSB  bool
	vendorCode uint8
	debugMask  uint16 // bit fnIdx == 1 when Function called MarkDebug()

	ifaceOwner [MaxInterfaces]int8
	epInOwner  [MaxEndpoints]int8
	epOutOwner [MaxEndpoints]int8
	strings    [MaxStrings]string
	winUSB     [MaxInterfaces]winUSBEntry
}

func (s *allocState) reset(maxEndpoints uint8, vendorCode uint8) {
	if maxEndpoints == 0 || maxEndpoints >= MaxEndpoints {
		maxEndpoints = MaxEndpoints - 1
	}
	if vendorCode == 0 {
		vendorCode = defaultVendorCodeMSOS20
	}
	*s = allocState{
		maxEP:      maxEndpoints,
		epInUsed:   0x0001, // EP0 IN reserved
		epOutUsed:  0x0001, // EP0 OUT reserved
		nextStr:    firstFunctionStringIndex,
		vendorCode: vendorCode,
	}
	for i := range s.ifaceOwner {
		s.ifaceOwner[i] = -1
	}
	for i := range s.epInOwner {
		s.epInOwner[i] = -1
		s.epOutOwner[i] = -1
	}
}

// Allocator is a short-lived handle passed to Function.Bind during
// Device.Register (before Start). It hands out conflict-free USB interface,
// endpoint, and string descriptor IDs from the Device's static tables and
// populates O(1) ISR routing tables.
type Allocator struct {
	state *allocState
	fnIdx uint8
}

// AllocInterfaces reserves count contiguous bInterfaceNumber values (for
// example 2 for CDC Control+Data, or 1 for HID or Vendor Bulk), records
// ownership in the ISR routing table, and returns the first interface number.
func (a *Allocator) AllocInterfaces(count uint8) (firstIface uint8, err error) {
	if a == nil || a.state == nil || count == 0 {
		return 0, corehal.ErrInvalidParameter
	}
	s := a.state
	if uint16(s.nextIface)+uint16(count) > MaxInterfaces {
		return 0, ErrTooManyInterfaces
	}
	first := s.nextIface
	for i := uint8(0); i < count; i++ {
		s.ifaceOwner[first+i] = int8(a.fnIdx)
	}
	s.nextIface += count
	return first, nil
}

// AllocEndpoint finds the lowest endpoint number in 1..maxEP whose requested
// direction(s) are free, marks epInUsed/epOutUsed, records ISR endpoint
// ownership, and returns the endpoint number.
func (a *Allocator) AllocEndpoint(in, out bool) (ep uint8, err error) {
	if a == nil || a.state == nil || (!in && !out) {
		return 0, corehal.ErrInvalidParameter
	}
	s := a.state
	for cand := uint8(1); cand <= s.maxEP; cand++ {
		mask := uint16(1) << cand
		if in && (s.epInUsed&mask) != 0 {
			continue
		}
		if out && (s.epOutUsed&mask) != 0 {
			continue
		}
		if in {
			s.epInUsed |= mask
			s.epInOwner[cand] = int8(a.fnIdx)
		}
		if out {
			s.epOutUsed |= mask
			s.epOutOwner[cand] = int8(a.fnIdx)
		}
		return cand, nil
	}
	return 0, ErrOutOfEndpoints
}

// AllocString registers an ASCII string in Device's string table (indices 4+,
// after 1=Manufacturer, 2=Product, 3=Serial) and returns its descriptor index.
// An empty string returns (0, nil) without consuming a slot.
func (a *Allocator) AllocString(str string) (index uint8, err error) {
	if a == nil || a.state == nil {
		return 0, corehal.ErrInvalidParameter
	}
	if str == "" {
		return 0, nil
	}
	s := a.state
	if int(s.nextStr) >= MaxStrings {
		return 0, ErrTooManyStrings
	}
	idx := s.nextStr
	s.strings[idx] = str
	s.nextStr++
	return idx, nil
}

// SetWinUSB records that interface iface should receive an MS OS 2.0 WinUSB
// compatible ID descriptor (and optional DeviceInterfaceGUIDs registry
// property, e.g. "{CDB3B5AD-293B-4663-AA36-1AAE46463776}"), causing Device to
// advertise bcdUSB = 0x0201 and serve BOS + MS OS 2.0 descriptors automatically.
func (a *Allocator) SetWinUSB(iface uint8, deviceInterfaceGUID string) error {
	if a == nil || a.state == nil {
		return corehal.ErrInvalidParameter
	}
	s := a.state
	if iface >= s.nextIface || s.ifaceOwner[iface] != int8(a.fnIdx) {
		return ErrInvalidInterface
	}
	s.winUSB[iface] = winUSBEntry{
		enabled: true,
		guid:    deviceInterfaceGUID,
	}
	s.hasWinUSB = true
	return nil
}

// MarkDebug marks the currently binding Function as exempt from
// Device.SetDebugFrozen(true) so its endpoints and callbacks remain active
// inside the USB ISR while application functions are halted at a breakpoint.
func (a *Allocator) MarkDebug() {
	if a == nil || a.state == nil {
		return
	}
	a.state.debugMask |= uint16(1) << a.fnIdx
}
