//go:build esp32

package radio

//sigo:cflag -I${SRCDIR}/include -I${SRCDIR}/include/esp32
//sigo:clib -L${SRCDIR}/lib/esp32 -T${SRCDIR}/ld/esp32_rom.ld -Wl,--wrap=free phy coexist rtc
