//go:build esp32

package bluetooth

/*
#cgo CFLAGS: -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32 -lbtdm_app
*/
import "C"
