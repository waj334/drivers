//go:build esp32s2

package wifi

import (
	wific "c/./wifi_headers.h"

	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

func wifiPhyEnableChip(_ bool) {}

func initWifiOsiFuncsChip(f *wific.wifi_osi_funcs_t) {
	f._phy_common_clock_enable = radio.OsiPhyEnableClock
	f._phy_common_clock_disable = radio.OsiPhyDisableClock
	f._slowclk_cal_get = radio.OsiSlowclkCalGet
	f._coex_pti_get = wific.coex_pti_get
}
