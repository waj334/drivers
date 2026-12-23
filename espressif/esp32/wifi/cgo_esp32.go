//go:build esp32

package wifi

/*
#cgo CFLAGS: -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32 -lnet80211 -lpp -lcore -lwpa_supplicant -lregulatory -lespnow -lmesh -lsmartconfig -lwapi
*/
import "C"
