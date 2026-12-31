//go:build esp32s2

package wifi

//sigo:cflag -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32s2
//sigo:clib -L${SRCDIR}/lib/esp32s2 net80211 pp core wpa_supplicant regulatory espnow mesh smartconfig wapi
