//go:build esp32s2

package radio

//sigo:cflag -I${SRCDIR}/include -I${SRCDIR}/include/esp32s2
//sigo:clib -L${SRCDIR}/lib/esp32s2 -T${SRCDIR}/ld/esp32s2_rom.ld -Wl,--wrap=free phy coexist
