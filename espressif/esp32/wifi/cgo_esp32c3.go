//go:build esp32c3

package wifi

//sigo:cflag -I${SRCDIR}/../internal/radio/include -I${SRCDIR}/../internal/radio/include/esp32c3
//sigo:clib -L${SRCDIR}/lib/esp32c3 net80211 pp core wpa_supplicant regulatory espnow mesh smartconfig wapi
