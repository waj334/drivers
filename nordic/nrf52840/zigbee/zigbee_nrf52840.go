//go:build nrf52840

package zigbee

import (
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/crypto"
	"pkg.si-go.dev/chip/arm/cortexm/platform/nordic/nrf52840/hal/radio"
	"pkg.si-go.dev/drivers/nordic/nrf52840/ieee802154"
	pzigbee "pkg.si-go.dev/drivers/protocol/zigbee"
)

// Node is the Zigbee node a Device runs: the portable stack over the
// nRF52840 MAC with NRF_ECB AES.
type Node = pzigbee.Node[*ieee802154.Device, crypto.ECB]

// HardwareConfig configures an nRF52840 Zigbee PRO / 3.0 radio and network node.
type HardwareConfig struct {
	Channel   uint8
	PANID     uint16
	ShortAddr uint16
	TxPower   radio.TxPower
	Network   NetworkConfig
}

// DefaultHardwareConfig returns standard Zigbee 3.0 parameters (Channel 15 @ 2425 MHz,
// PAN 0x1A62, ShortAddr 0x1001, +4 dBm).
func DefaultHardwareConfig() HardwareConfig {
	return HardwareConfig{
		Channel:   15,
		PANID:     0x1A62,
		ShortAddr: 0x1001,
		TxPower:   radio.TxPowerPos4dBm,
		Network:   DefaultNetworkConfig(),
	}
}

// Device binds an nRF52840 IEEE 802.15.4 MAC instance (under radio.ProtoZigbee)
// to a Zigbee PRO / 3.0 NWK/APS/ZCL Node.
type Device struct {
	MAC  *ieee802154.Device
	Node *Node
}

// NewDevice constructs an nRF52840 Zigbee PRO / 3.0 hardware controller.
func NewDevice(cfg HardwareConfig) (*Device, error) {
	macCfg := ieee802154.DefaultConfig()
	macCfg.Owner = radio.ProtoZigbee
	if cfg.Channel != 0 {
		macCfg.Channel = cfg.Channel
	}
	if cfg.PANID != 0 {
		macCfg.PANID = cfg.PANID
	}
	if cfg.ShortAddr != 0 {
		macCfg.ShortAddr = cfg.ShortAddr
	}
	macCfg.TxPower = cfg.TxPower

	mac, err := ieee802154.New(macCfg)
	if err != nil {
		return nil, err
	}
	return &Device{
		MAC:  mac,
		Node: pzigbee.NewNode(mac, crypto.ECB{}, cfg.Network),
	}, nil
}

// Open claims NRF_RADIO for ProtoZigbee and initializes the 250 kbps 802.15.4 PHY.
func (d *Device) Open() error {
	return d.MAC.Open()
}

// Close releases NRF_RADIO.
func (d *Device) Close() {
	d.MAC.Close()
}
