//go:build esp32c3 || esp32s3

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

func initWifiOsiFuncsChip(f *wific.wifi_osi_funcs_t) {
	f._slowclk_cal_get = radio.OsiSlowclkCalGet
	f._coex_pti_get = wific.coex_pti_get
}
