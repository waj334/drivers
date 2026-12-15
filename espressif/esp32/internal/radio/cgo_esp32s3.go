//go:build esp32s3

package radio

/*
#cgo CFLAGS: -I${SRCDIR}/include -I${SRCDIR}/include/esp32s3
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32s3 -T${SRCDIR}/ld/esp32s3_rom.ld -Wl,--wrap=free -lphy -lcoexist
*/
import "C"
