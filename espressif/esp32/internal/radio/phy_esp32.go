//go:build esp32

package radio

import radioc "c/./radio_headers.h"

var (
	sigoPhyDigRegs      [21]uint32
	sigoPhyHasDigBackup bool
)

var sigoPhyInitDataDefault = radioc.esp_phy_init_data_t{
	params: [128]uint8{
		0x03, 0x03, 0x05, 0x09, 0x06, 0x05, 0x03, 0x06,
		0x05, 0x04, 0x06, 0x04, 0x05, 0x00, 0x00, 0x00,
		0x00, 0x05, 0x09, 0x06, 0x05, 0x03, 0x06, 0x05,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0xfc, 0xfc, 0xfe, 0xf0, 0xf0, 0xf0, 0xe0, 0xe0,
		0xe0, 0x18, 0x18, 0x18, 80, 72, 66, 60,
		56, 52, 0, 1, 1, 2, 2, 3,
		4, 5, 0, 0, 0, 0, 0, 0,
	},
}

func phyWakeupChip() {
	if sigoPhyHasDigBackup {
		radioc.phy_dig_reg_backup(false, &sigoPhyDigRegs[0])
		sigoPhyHasDigBackup = false
	}
}

func phyCalibrateChip(cal *radioc.esp_phy_calibration_data_t) {
	radioc.phy_init_param_set(1)
	*cal = radioc.esp_phy_calibration_data_t{}
	lvl := osLock()
	radioc.register_chipv7_phy(&sigoPhyInitDataDefault, cal, radioc.PHY_RF_CAL_FULL)
	osUnlock(lvl)
}

func phyPowerDownChip() {
	radioc.phy_dig_reg_backup(true, &sigoPhyDigRegs[0])
	sigoPhyHasDigBackup = true
	radioc.phy_close_rf()
}

func phyResetChip() {
	sigoPhyHasDigBackup = false
}

func initCoexAdapterChip(f *radioc.coex_adapter_funcs_t) {
	f._spin_lock_create = OsiSpinLockCreate
	f._spin_lock_delete = OsiSpinLockDelete
	f._int_disable = OsiWifiIntDisable
	f._int_enable = OsiWifiIntRestore
}
