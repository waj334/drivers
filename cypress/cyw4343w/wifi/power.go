package wifi

import (
	"encoding/binary"
	"time"
)

// PowerSaveMode is the firmware 802.11 power save mode (WLC_SET_PM).
type PowerSaveMode uint32

const (
	// PowerSaveOff keeps the radio awake.
	PowerSaveOff PowerSaveMode = 0
	// PowerSaveLegacy (PM1) uses PS-Poll, trading throughput for power.
	PowerSaveLegacy PowerSaveMode = 1
	// PowerSaveFast (PM2) wakes on traffic and returns to sleep after a delay.
	PowerSaveFast PowerSaveMode = 2
)

const (
	pm2SleepRetMin = 10 * time.Millisecond
	pm2SleepRetMax = 2000 * time.Millisecond

	maxMulticastEntries = 10
)

// EnablePowerSave enables legacy (PM1) power save on the station interface.
func (c *Cyw4343w[HostT, CacheT]) EnablePowerSave() error {
	return c.setIoctlU32(staInterface, wlcSetPm, uint32(PowerSaveLegacy))
}

// EnablePowerSaveWithThroughput enables PM2 power save. The radio stays awake
// while there is traffic and returns to sleep returnToSleep (10 ms to 2 s, in
// 10 ms steps) after the last packet.
func (c *Cyw4343w[HostT, CacheT]) EnablePowerSaveWithThroughput(returnToSleep time.Duration) error {
	if returnToSleep < pm2SleepRetMin || returnToSleep > pm2SleepRetMax {
		return ErrBadArgument
	}

	ms := uint32(returnToSleep/time.Millisecond) / 10 * 10
	if err := c.setIovarU32(staInterface, IovarStrPm2SleepRet, ms); err != nil {
		return err
	}

	return c.setIoctlU32(staInterface, wlcSetPm, uint32(PowerSaveFast))
}

// DisablePowerSave turns power save off.
func (c *Cyw4343w[HostT, CacheT]) DisablePowerSave() error {
	return c.setIoctlU32(staInterface, wlcSetPm, uint32(PowerSaveOff))
}

// PowerSave returns the current power save mode.
func (c *Cyw4343w[HostT, CacheT]) PowerSave() (PowerSaveMode, error) {
	v, err := c.getIoctlU32(staInterface, wlcGetPm)
	return PowerSaveMode(v), err
}

// ListenIntervalUnit is the unit of a listen interval.
type ListenIntervalUnit uint8

const (
	// ListenIntervalBeacon measures the interval in beacon periods.
	ListenIntervalBeacon ListenIntervalUnit = iota
	// ListenIntervalDTIM measures the interval in DTIM periods.
	ListenIntervalDTIM
)

// ListenInterval reports how often the station wakes to receive beacons.
type ListenInterval struct {
	Beacon uint8  // Wake every N beacons (used when DTIM is 0).
	DTIM   uint8  // Wake every N DTIMs.
	Assoc  uint16 // Listen interval advertised to the AP at association.
}

// SetListenInterval sets how often the station wakes for beacons while in
// power save. The value advertised to the AP takes effect on the next
// association.
func (c *Cyw4343w[HostT, CacheT]) SetListenInterval(interval uint8, unit ListenIntervalUnit) error {
	var dtim uint8
	switch unit {
	case ListenIntervalDTIM:
		dtim = interval
	case ListenIntervalBeacon:
		// A DTIM interval of 0 makes the firmware use the beacon interval.
		if err := c.setIovarU32(staInterface, IovarStrListenIntervalBeacon, uint32(interval)); err != nil {
			return err
		}
	default:
		return ErrBadArgument
	}

	if err := c.setIovarU32(staInterface, IovarStrListenIntervalDtim, uint32(dtim)); err != nil {
		return err
	}
	return c.setIovarU32(staInterface, IovarStrListenIntervalAssoc, uint32(interval))
}

// GetListenInterval returns the current listen interval configuration.
func (c *Cyw4343w[HostT, CacheT]) GetListenInterval() (ListenInterval, error) {
	var li ListenInterval

	v, err := c.getIovarU32(staInterface, IovarStrListenIntervalBeacon)
	if err != nil {
		return li, err
	}
	li.Beacon = uint8(v)

	if v, err = c.getIovarU32(staInterface, IovarStrListenIntervalDtim); err != nil {
		return li, err
	}
	li.DTIM = uint8(v)

	if v, err = c.getIovarU32(staInterface, IovarStrListenIntervalAssoc); err != nil {
		return li, err
	}
	li.Assoc = uint16(v)
	return li, nil
}

func isMulticast(mac [6]byte) bool {
	return mac[0]&0x01 != 0
}

// multicastList reads the firmware multicast filter list.
func (c *Cyw4343w[HostT, CacheT]) multicastList() ([maxMulticastEntries][6]byte, int, error) {
	var list [maxMulticastEntries][6]byte
	const listLen = 4 + maxMulticastEntries*6
	resp, err := c.iovar(staInterface, IovarStrMcastList, false, nil, len(IovarStrMcastList)+1+listLen)
	if err != nil {
		return list, 0, err
	}

	if len(resp.Data) < 4 {
		resp.Close()
		return list, 0, errInvalidCommand
	}
	n := int(binary.LittleEndian.Uint32(resp.Data))
	n = min(min(n, maxMulticastEntries), (len(resp.Data)-4)/6)
	for i := 0; i < n; i++ {
		for j := 0; j < 6; j++ {
			list[i][j] = resp.Data[4+6*i+j]
		}
	}
	resp.Close()
	return list, n, nil
}

func (c *Cyw4343w[HostT, CacheT]) setMulticastList(list [maxMulticastEntries][6]byte, n int) error {
	b, req, err := c.beginIovar(staInterface, IovarStrMcastList, true, 4+6*n, 0)
	if err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(b, uint32(n))
	for i := 0; i < n; i++ {
		for j := 0; j < 6; j++ {
			b[4+6*i+j] = list[i][j]
		}
	}
	return c.execControlClose(req)
}

// RegisterMulticastAddress adds mac to the multicast filter so frames sent to
// it are delivered (needed for IPv6, mDNS and similar).
func (c *Cyw4343w[HostT, CacheT]) RegisterMulticastAddress(mac [6]byte) error {
	if !isMulticast(mac) {
		return ErrNotMulticast
	}

	c.mcastMutex.Lock()

	list, n, err := c.multicastList()
	if err != nil {
		c.mcastMutex.Unlock()
		return err
	}
	for i := 0; i < n; i++ {
		if list[i] == mac {
			c.mcastMutex.Unlock()
			return nil
		}
	}
	if n >= maxMulticastEntries {
		c.mcastMutex.Unlock()
		return ErrMulticastListFull
	}
	list[n] = mac
	err = c.setMulticastList(list, n+1)
	c.mcastMutex.Unlock()
	return err
}

// UnregisterMulticastAddress removes mac from the multicast filter.
func (c *Cyw4343w[HostT, CacheT]) UnregisterMulticastAddress(mac [6]byte) error {
	if !isMulticast(mac) {
		return ErrNotMulticast
	}

	c.mcastMutex.Lock()

	list, n, err := c.multicastList()
	if err != nil {
		c.mcastMutex.Unlock()
		return err
	}
	for i := 0; i < n; i++ {
		if list[i] == mac {
			for j := i; j+1 < n; j++ {
				list[j] = list[j+1]
			}
			err = c.setMulticastList(list, n-1)
			c.mcastMutex.Unlock()
			return err
		}
	}
	c.mcastMutex.Unlock()
	return ErrNotRegistered
}

// SetAllMulticast makes the firmware deliver all multicast frames when enable
// is true, bypassing the multicast filter list.
func (c *Cyw4343w[HostT, CacheT]) SetAllMulticast(enable bool) error {
	v := uint32(0)
	if enable {
		v = 1
	}
	return c.setIovarU32(staInterface, IovarStrAllmulti, v)
}
