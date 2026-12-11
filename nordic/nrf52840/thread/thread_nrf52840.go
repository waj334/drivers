//go:build nrf52840

package thread

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	"pkg.si-go.dev/drivers/nordic/nrf52840/ieee802154"
	pthread "pkg.si-go.dev/drivers/protocol/thread"
)

// Node is the Thread node a Device runs: the portable stack over the
// nRF52840 MAC with NRF_ECB AES.
type Node = pthread.Node[*ieee802154.Device, crypto.ECB]

// HardwareConfig configures an nRF52840 Thread 1.3 radio and network node.
type HardwareConfig struct {
	Channel uint8
	PANID   uint16
	TxPower radio.TxPower
	Network NetworkConfig
}

// DefaultHardwareConfig returns ready-to-use nRF52840 Thread 1.3 parameters
// (Channel 15 @ 2425 MHz, PAN 0x1234, +4 dBm).
func DefaultHardwareConfig() HardwareConfig {
	netCfg := DefaultNetworkConfig()
	return HardwareConfig{
		Channel: 15,
		PANID:   0x1234,
		TxPower: radio.TxPowerPos4dBm,
		Network: netCfg,
	}
}

// Device owns an nRF52840 IEEE 802.15.4 MAC instance (under radio.ProtoThread)
// and a Thread 1.3 6LoWPAN/UDP/MLE Node.
type Device struct {
	MAC  *ieee802154.Device
	Node *Node
}

// NewDevice constructs an nRF52840 Thread 1.3 hardware controller.
func NewDevice(cfg HardwareConfig) (*Device, error) {
	macCfg := ieee802154.DefaultConfig()
	macCfg.Owner = radio.ProtoThread
	if cfg.Channel != 0 {
		macCfg.Channel = cfg.Channel
	}
	if cfg.PANID != 0 {
		macCfg.PANID = cfg.PANID
	}
	macCfg.ShortAddr = cfg.Network.RLOC16
	macCfg.TxPower = cfg.TxPower

	mac, err := ieee802154.New(macCfg)
	if err != nil {
		return nil, err
	}
	return &Device{
		MAC:  mac,
		Node: pthread.NewNode(mac, crypto.ECB{}, cfg.Network),
	}, nil
}

// Open claims NRF_RADIO for ProtoThread and configures the 250 kbps 802.15.4 PHY.
func (d *Device) Open() error {
	return d.MAC.Open()
}

// Close releases NRF_RADIO.
func (d *Device) Close() {
	d.MAC.Close()
}
