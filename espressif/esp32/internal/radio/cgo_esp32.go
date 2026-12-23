//go:build esp32

package radio

/*
#cgo CFLAGS: -I${SRCDIR}/include -I${SRCDIR}/include/esp32
#cgo LDFLAGS: -L${SRCDIR}/lib/esp32 -T${SRCDIR}/ld/esp32_rom.ld -Wl,--wrap=free -lphy -lcoexist -lrtc
*/
import "C"
