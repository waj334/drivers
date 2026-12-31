//go:build esp32

package wifi

import (
	wific "c/./wifi_headers.h"

	"pkg.si-go.dev/drivers/espressif/esp32/internal/radio"
)

func wifiPhyEnableChip(enable bool) {
	if enable {
		wific.phy_wifi_enable_set(1)
	} else {
		wific.phy_wifi_enable_set(0)
	}
}

func sigoCoexPtiGet(_ uint32, pti *uint8) int32 {
	if pti != nil {
		*pti = 0
	}
	return 0
}

func initWifiOsiFuncsChip(f *wific.wifi_osi_funcs_t) {
	f._phy_common_clock_enable = radio.OsiPhyEnableClock
	f._phy_common_clock_disable = radio.OsiPhyDisableClock
	f._coex_pti_get = sigoCoexPtiGet
}
