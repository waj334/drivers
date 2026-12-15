//go:build esp32s2

package wifi

/*
#cgo CFLAGS: -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32s2
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32s2 -lnet80211 -lpp -lcore -lwpa_supplicant -lregulatory -lespnow -lmesh -lsmartconfig -lwapi
*/
import "C"
