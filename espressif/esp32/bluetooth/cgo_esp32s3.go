//go:build esp32s3

package bluetooth

/*
#cgo CFLAGS: -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32s3
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32s3 -lbtdm_app -lbtbb
*/
import "C"
