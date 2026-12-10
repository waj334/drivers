//go:build esp32s3

package wifi

/*
#cgo CFLAGS: -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32s3
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32s3 -lnet80211 -lpp -lcore -lwpa_supplicant -lregulatory -lespnow -lmesh -lsmartconfig -lwapi
*/
import "C"
