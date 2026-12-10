//go:build esp32c3

package bluetooth

/*
#cgo CFLAGS: -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32c3
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32c3 -lbtdm_app -lbtbb
*/
import "C"
