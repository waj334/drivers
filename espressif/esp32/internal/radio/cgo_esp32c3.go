//go:build esp32c3

package radio

/*
#cgo CFLAGS: -I${SRCDIR}/include -I${SRCDIR}/include/esp32c3
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32c3 -T${SRCDIR}/ld/esp32c3_rom.ld -Wl,--wrap=free -lphy -lcoexist
*/
import "C"
