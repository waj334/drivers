//go:build esp32s3

package radio

//sigo:cflag -I${SRCDIR}/include -I${SRCDIR}/include/esp32s3
//sigo:clib -L${SRCDIR}/lib/esp32s3 -T${SRCDIR}/ld/esp32s3_rom.ld -Wl,--wrap=free phy coexist
