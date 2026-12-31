//go:build esp32

package wifi

//sigo:cflag -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32
//sigo:clib -L${SRCDIR}/lib/esp32 net80211 pp core wpa_supplicant regulatory espnow mesh smartconfig wapi
