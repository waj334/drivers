//go:build esp32c3

package radio

//sigo:cflag -I${SRCDIR}/include -I${SRCDIR}/include/esp32c3
//sigo:clib -L${SRCDIR}/lib/esp32c3 -T${SRCDIR}/ld/esp32c3_rom.ld -Wl,--wrap=free phy coexist
