package winc

import (
	"os"
	"sync"
)

var (
	debugMu  sync.Mutex
	debugBuf [192]byte
)

func dbgPutStr(b []byte, n int, s string) int {
	return n + copy(b[n:], s)
}

func dbgPutUint(b []byte, n int, v uint32) int {
	var tmp [10]byte
	i := len(tmp)
	for {
		i--
		tmp[i] = byte('0' + v%10)
		v /= 10
		if v == 0 {
			break
		}
	}
	for ; i < len(tmp) && n < len(b); i++ {
		b[n] = tmp[i]
		n++
	}
	return n
}

func dbgPutHexByte(b []byte, n int, v byte) int {
	const hex = "0123456789abcdef"
	if n+2 > len(b) {
		return n
	}
	b[n] = hex[v>>4]
	b[n+1] = hex[v&0x0F]
	return n + 2
}

func dbgPutHexU32(b []byte, n int, v uint32) int {
	const hex = "0123456789abcdef"
	n = dbgPutStr(b, n, "0x")
	if v == 0 {
		if n < len(b) {
			b[n] = '0'
			return n + 1
		}
		return n
	}
	var tmp [8]byte
	i := len(tmp)
	for v != 0 {
		i--
		tmp[i] = hex[v&0x0F]
		v >>= 4
	}
	for ; i < len(tmp) && n < len(b); i++ {
		b[n] = tmp[i]
		n++
	}
	return n
}

func dbgPutMAC(b []byte, n int, mac []byte) int {
	for i := 0; i < 6; i++ {
		if i > 0 && n < len(b) {
			b[n] = ':'
			n++
		}
		n = dbgPutHexByte(b, n, mac[i])
	}
	return n
}

func dbgFlush(n int) {
	if os.Stdout != nil && n > 0 {
		_, _ = os.Stdout.Write(debugBuf[:n])
	}
}

func debugLogErr(prefix string, err error) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, prefix)
	if err != nil {
		n = dbgPutStr(b, n, err.Error())
	}
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogU32(prefix string, val uint32, suffix string) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, prefix)
	n = dbgPutUint(b, n, val)
	n = dbgPutStr(b, n, suffix)
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogHif(dir string, group GroupID, op OpcodeID, length uint16, addr uint32) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[WINC] ")
	n = dbgPutStr(b, n, dir)
	n = dbgPutStr(b, n, " gid=")
	n = dbgPutUint(b, n, uint32(group))
	n = dbgPutStr(b, n, " op=")
	n = dbgPutUint(b, n, uint32(op))
	n = dbgPutStr(b, n, " len=")
	n = dbgPutUint(b, n, uint32(length))
	n = dbgPutStr(b, n, " addr=")
	n = dbgPutHexU32(b, n, addr)
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogEthFrame(dir string, frame []byte) {
	if len(frame) < EthernetHeaderLength {
		return
	}
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[WINC ")
	n = dbgPutStr(b, n, dir)
	n = dbgPutStr(b, n, "] len=")
	n = dbgPutUint(b, n, uint32(len(frame)))
	n = dbgPutStr(b, n, " dst=")
	n = dbgPutMAC(b, n, frame[0:6])
	n = dbgPutStr(b, n, " src=")
	n = dbgPutMAC(b, n, frame[6:12])
	n = dbgPutStr(b, n, " type=0x")
	n = dbgPutHexByte(b, n, frame[12])
	n = dbgPutHexByte(b, n, frame[13])
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}
