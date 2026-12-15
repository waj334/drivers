//go:build esp32s2

package radio

/*
#cgo CFLAGS: -I${SRCDIR}/include -I${SRCDIR}/include/esp32s2
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32s2 -T${SRCDIR}/ld/esp32s2_rom.ld -Wl,--wrap=free -lphy -lcoexist
*/
import "C"
