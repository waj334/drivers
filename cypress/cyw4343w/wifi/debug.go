package wifi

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

func dbgPutHexU16(b []byte, n int, v uint16) int {
	const hex = "0123456789abcdef"
	n = dbgPutStr(b, n, "0x")
	if v == 0 {
		if n < len(b) {
			b[n] = '0'
			return n + 1
		}
		return n
	}
	var tmp [4]byte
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

func debugLogUnknownChan(ch uint8, size uint16) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[POLL] rx unknown channel=")
	n = dbgPutUint(b, n, uint32(ch))
	n = dbgPutStr(b, n, ", len=")
	n = dbgPutUint(b, n, uint32(size))
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogCreditUpdate(seq, oldMax, newMax uint8) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[CREDIT] update: seq=")
	n = dbgPutUint(b, n, uint32(seq))
	n = dbgPutStr(b, n, " oldMax=")
	n = dbgPutUint(b, n, uint32(oldMax))
	n = dbgPutStr(b, n, " newMax=")
	n = dbgPutUint(b, n, uint32(newMax))
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogCreditState(label string, seq, max uint8) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, label)
	n = dbgPutUint(b, n, uint32(seq))
	n = dbgPutStr(b, n, " max=")
	n = dbgPutUint(b, n, uint32(max))
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogRxFrame(index int, frame []byte) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[RX] if=")
	n = dbgPutUint(b, n, uint32(index))
	n = dbgPutStr(b, n, " len=")
	n = dbgPutUint(b, n, uint32(len(frame)))
	n = dbgPutStr(b, n, " dst=")
	n = dbgPutMAC(b, n, frame[0:6])
	n = dbgPutStr(b, n, " src=")
	n = dbgPutMAC(b, n, frame[6:12])
	n = dbgPutStr(b, n, " type=")
	n = dbgPutHexByte(b, n, frame[12])
	n = dbgPutHexByte(b, n, frame[13])
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogTxFrame(index uint8, frame []byte, seq, max uint8) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[TX] if=")
	n = dbgPutUint(b, n, uint32(index))
	n = dbgPutStr(b, n, " len=")
	n = dbgPutUint(b, n, uint32(len(frame)))
	n = dbgPutStr(b, n, " dst=")
	n = dbgPutMAC(b, n, frame[0:6])
	n = dbgPutStr(b, n, " src=")
	n = dbgPutMAC(b, n, frame[6:12])
	n = dbgPutStr(b, n, " type=")
	n = dbgPutHexByte(b, n, frame[12])
	n = dbgPutHexByte(b, n, frame[13])
	n = dbgPutStr(b, n, " seq=")
	n = dbgPutUint(b, n, uint32(seq))
	n = dbgPutStr(b, n, " max=")
	n = dbgPutUint(b, n, uint32(max))
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}

func debugLogEvent(typ, status, reason uint32, flags uint16, bss uint8) {
	debugMu.Lock()
	b := debugBuf[:]
	n := dbgPutStr(b, 0, "[EVENT] type=")
	n = dbgPutUint(b, n, typ)
	n = dbgPutStr(b, n, " status=")
	n = dbgPutUint(b, n, status)
	n = dbgPutStr(b, n, " reason=")
	n = dbgPutUint(b, n, reason)
	n = dbgPutStr(b, n, " flags=")
	n = dbgPutHexU16(b, n, flags)
	n = dbgPutStr(b, n, " bss=")
	n = dbgPutUint(b, n, uint32(bss))
	n = dbgPutStr(b, n, "\n")
	dbgFlush(n)
	debugMu.Unlock()
}
