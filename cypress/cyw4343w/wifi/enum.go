package wifi

type resourceType uint8

const (
	wlanFirmware resourceType = iota
	wlanNvram
	wlanClm
)
