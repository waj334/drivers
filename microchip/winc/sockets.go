package winc

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

//sigo:extern netNotify net.notify
func netNotify()

const (
	maxTCPSockets = 7 // WINC firmware TCP socket IDs: 0..6
	maxUDPSockets = 4 // WINC firmware UDP socket IDs: 7..10

	maxSocketSendChunk = 1400
	maxHostnameSize    = 64
	afInet             = 2

	tcpTxPacketOffset = 80
	udpTxPacketOffset = 68
	sslTxPacketOffset = 85

	// GroupIP (M2M_REQ_GROUP_IP) socket command opcodes.
	opSocketBind        OpcodeID = 0x41
	opSocketListen      OpcodeID = 0x42
	opSocketAccept      OpcodeID = 0x43
	opSocketConnect     OpcodeID = 0x44
	opSocketSend        OpcodeID = 0x45
	opSocketRecv        OpcodeID = 0x46
	opSocketSendTo      OpcodeID = 0x47
	opSocketRecvFrom    OpcodeID = 0x48
	opSocketClose       OpcodeID = 0x49
	opSocketDNSResolve  OpcodeID = 0x4A
	opSocketSSLConnect  OpcodeID = 0x4B
	opSocketSSLSend     OpcodeID = 0x4C
	opSocketSSLRecv     OpcodeID = 0x4D
	opSocketSSLClose    OpcodeID = 0x4E
	opSocketSetOpt      OpcodeID = 0x4F
	opSocketSSLCreate   OpcodeID = 0x50
	opSocketSSLSetOpt   OpcodeID = 0x51
	opSocketSSLBind     OpcodeID = 0x54
	opSocketSSLExpCheck OpcodeID = 0x55

	// SSL flags & options.
	sslFlagActive     uint8 = 1 << 0
	sslFlagBypassX509 uint8 = 1 << 1
	sslFlagNoTxCopy   uint8 = 1 << 5
	sslFlagCheckSNI   uint8 = 1 << 6

	soSSLSNI uint8 = 0x02

	// Firmware socket status codes (sint8 / sint16).
	sockErrNoError       int16 = 0
	sockErrInvalidAddr   int16 = -1
	sockErrAddrInUse     int16 = -2
	sockErrMaxTCPSock    int16 = -3
	sockErrMaxUDPSock    int16 = -4
	sockErrInvalidArg    int16 = -6
	sockErrMaxListenSock int16 = -7
	sockErrInvalid       int16 = -9
	sockErrAddrRequired  int16 = -11
	sockErrConnAborted   int16 = -12
	sockErrTimeout       int16 = -13
	sockErrBufferFull    int16 = -14

	defaultSocketOpTimeout = 5 * time.Second
)

type tcpSockState uint8

const (
	tcpSockUnused tcpSockState = iota
	tcpSockIdle
	tcpSockBinding
	tcpSockBound
	tcpSockListening
	tcpSockListenReady
	tcpSockConnecting
	tcpSockConnected
)

type wincTCPSocket struct {
	inUse       bool
	isSSL       bool
	sslFlags    uint8
	state       tcpSockState
	sessionID   uint16
	dataOffset  uint16
	local       net.TCPAddr
	remote      net.TCPAddr
	opStatus    int8
	opDone      bool
	recvPending bool
	sendPending bool
	sendDone    bool
	sentBytes   int16
	eof         bool
	rxErr       error

	// Static accept queue for listening sockets (at most maxTCPSockets entries).
	acceptQ    [maxTCPSockets]int8
	acceptHead uint8
	acceptCnt  uint8
}

type wincUDPSocket struct {
	inUse       bool
	bound       bool
	binding     bool
	sessionID   uint16
	local       net.UDPAddr
	remote      net.UDPAddr
	hasRemote   bool
	lastFrom    net.UDPAddr
	opStatus    int8
	opDone      bool
	recvPending bool
	rxErr       error
}

func sockStatusError(code int16) error {
	switch code {
	case sockErrNoError:
		return nil
	case sockErrAddrInUse:
		return errors.New("winc: address already in use")
	case sockErrMaxTCPSock, sockErrMaxUDPSock, sockErrMaxListenSock:
		return ErrNoFreeSockets
	case sockErrInvalidAddr, sockErrInvalidArg, sockErrAddrRequired:
		return ErrBadArgument
	case sockErrConnAborted:
		return net.ErrClosed
	case sockErrTimeout:
		return net.ErrDeadlineExceeded
	case sockErrBufferFull:
		return net.ErrWouldBlock
	default:
		return ErrSocketFailed
	}
}

func encodeSockAddr(dst []byte, ip [4]byte, port int) {
	binary.LittleEndian.PutUint16(dst[0:2], afInet)
	binary.BigEndian.PutUint16(dst[2:4], uint16(port))
	dst[4] = ip[0]
	dst[5] = ip[1]
	dst[6] = ip[2]
	dst[7] = ip[3]
}

func decodeSockAddr(src []byte) ([4]byte, int) {
	port := int(binary.BigEndian.Uint16(src[2:4]))
	return [4]byte{src[4], src[5], src[6], src[7]}, port
}

func (d *Device[SPIT, PinT, CacheT]) resetSocketsLocked() {
	d.sockMu.Lock()
	for i := range d.tcpSockets {
		d.tcpSockets[i] = wincTCPSocket{}
	}
	for i := range d.udpSockets {
		d.udpSockets[i] = wincUDPSocket{}
	}
	d.dnsDone = false
	d.dnsIP = [4]byte{}
	d.sockMu.Unlock()
}

func (d *Device[SPIT, PinT, CacheT]) onWifiDisconnected() {
	d.sockMu.Lock()
	for i := range d.tcpSockets {
		s := &d.tcpSockets[i]
		if s.inUse {
			s.eof = true
			if s.state == tcpSockConnecting || s.state == tcpSockBinding || s.state == tcpSockListening {
				s.opStatus = int8(sockErrConnAborted)
				s.opDone = true
			}
			if s.sendPending {
				s.sentBytes = sockErrConnAborted
				s.sendDone = true
			}
		}
	}
	for i := range d.udpSockets {
		u := &d.udpSockets[i]
		if u.inUse && u.binding {
			u.opStatus = int8(sockErrConnAborted)
			u.opDone = true
		}
	}
	d.sockMu.Unlock()
}

func (d *Device[SPIT, PinT, CacheT]) checkNormalMode() error {
	if !d.initialized {
		return ErrNotInitialized
	}
	if d.mode != ModeNormal {
		return ErrNotNormalMode
	}
	d.ensureSocketPoller()
	return nil
}

// EnsureStartPoll starts the background WINC event polling goroutine if it is
// not already running. It is idempotent and safe to call before or after
// Initialize.
func (d *Device[SPIT, PinT, CacheT]) EnsureStartPoll() {
	d.ensureSocketPoller()
}

func (d *Device[SPIT, PinT, CacheT]) ensureSocketPoller() {
	if d.pollerStarted.CompareAndSwap(0, 1) {
		go d.socketPollLoop()
	}
}

//sigo:stacksize 2048
func (d *Device[SPIT, PinT, CacheT]) socketPollLoop() {
	for {
		if d.initialized {
			_ = d.Poll()
		}
		d.irqEvent.WaitTimeout(5 * time.Millisecond)
	}
}

// SocketWake nudges the WINC event poller to service pending interrupts.
func (d *Device[SPIT, PinT, CacheT]) SocketWake() {
	d.irqEvent.Signal()
}

func (d *Device[SPIT, PinT, CacheT]) nextSessionLocked() uint16 {
	d.nextSessionID++
	if d.nextSessionID == 0 {
		d.nextSessionID = 1
	}
	return d.nextSessionID
}

func (d *Device[SPIT, PinT, CacheT]) nextEphemeralPortLocked() int {
	if d.nextEphPort < 49152 || d.nextEphPort >= 65500 {
		d.nextEphPort = 49152
	} else {
		d.nextEphPort++
	}
	return int(d.nextEphPort)
}

// allocTCPSocketLocked allocates a free TCP socket ID (0..6). Outbound/listen
// allocations scan from 6 down to 0 when outbound is true so firmware-chosen
// accepted sockets (which start from low indices) rarely collide.
func (d *Device[SPIT, PinT, CacheT]) allocTCPSocketLocked(outbound bool) (int8, uint16, bool) {
	if outbound {
		for i := maxTCPSockets - 1; i >= 0; i-- {
			if !d.tcpSockets[i].inUse {
				sid := d.nextSessionLocked()
				d.tcpSockets[i] = wincTCPSocket{
					inUse:      true,
					state:      tcpSockIdle,
					sessionID:  sid,
					dataOffset: tcpTxPacketOffset,
				}
				return int8(i), sid, true
			}
		}
	} else {
		for i := 0; i < maxTCPSockets; i++ {
			if !d.tcpSockets[i].inUse {
				sid := d.nextSessionLocked()
				d.tcpSockets[i] = wincTCPSocket{
					inUse:      true,
					state:      tcpSockIdle,
					sessionID:  sid,
					dataOffset: tcpTxPacketOffset,
				}
				return int8(i), sid, true
			}
		}
	}
	return -1, 0, false
}

func (d *Device[SPIT, PinT, CacheT]) allocUDPSocketLocked() (int8, uint16, bool) {
	for i := 0; i < maxUDPSockets; i++ {
		if !d.udpSockets[i].inUse {
			sid := d.nextSessionLocked()
			d.udpSockets[i] = wincUDPSocket{
				inUse:     true,
				sessionID: sid,
			}
			return int8(maxTCPSockets + i), sid, true
		}
	}
	return -1, 0, false
}

func (d *Device[SPIT, PinT, CacheT]) localIPv4() [4]byte {
	d.stateMutex.Lock()
	ip := d.ipConfig.IP
	ap := d.apEnabled
	d.stateMutex.Unlock()
	if ip == ([4]byte{}) && ap {
		return [4]byte{192, 168, 1, 1}
	}
	return ip
}

func (d *Device[SPIT, PinT, CacheT]) waitWhilerxHeld(deadline time.Time) error {
	for {
		d.hifMutex.Lock()
		held := d.rxHeld
		d.hifMutex.Unlock()
		if !held {
			return nil
		}
		waitCh := net.NotifySnapshot()
		d.irqEvent.Signal()
		if err := net.Wait(waitCh, nil, deadline, nil); err != nil {
			return err
		}
	}
}

func (d *Device[SPIT, PinT, CacheT]) bindTCPSocket(sock int8, sid uint16, isSSL bool, laddr net.TCPAddr, deadline time.Time) error {
	d.sockMu.Lock()
	s := &d.tcpSockets[sock]
	s.state = tcpSockBinding
	s.opDone = false
	s.opStatus = 0
	d.sockMu.Unlock()

	op := opSocketBind
	if isSSL {
		op = opSocketSSLBind
	}

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:12]
	clear(cmd)
	encodeSockAddr(cmd[0:8], laddr.IP, laddr.Port)
	cmd[8] = byte(sock)
	binary.LittleEndian.PutUint16(cmd[10:12], sid)
	err := d.hifSend(GroupIP, op, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		return err
	}
	d.irqEvent.Signal()

	if deadline.IsZero() {
		deadline = time.Now().Add(defaultSocketOpTimeout)
	}
	for {
		waitCh := net.NotifySnapshot()
		d.sockMu.Lock()
		done := d.tcpSockets[sock].opDone
		status := d.tcpSockets[sock].opStatus
		d.sockMu.Unlock()
		if done {
			if status != 0 {
				return sockStatusError(int16(status))
			}
			d.sockMu.Lock()
			d.tcpSockets[sock].state = tcpSockBound
			d.tcpSockets[sock].local = laddr
			d.sockMu.Unlock()
			return nil
		}
		d.irqEvent.Signal()
		if err := net.Wait(waitCh, nil, deadline, nil); err != nil {
			return err
		}
	}
}

// SocketDial opens a ModeNormal TCP socket on the WINC and connects to raddr.
// The returned uint32 handle is the WINC socket number (0..6).
func (d *Device[SPIT, PinT, CacheT]) SocketDial(raddr, laddr *net.TCPAddr, deadline time.Time) (uint32, net.TCPAddr, error) {
	if err := d.checkNormalMode(); err != nil {
		return 0, net.TCPAddr{}, err
	}
	if raddr == nil {
		return 0, net.TCPAddr{}, ErrBadArgument
	}
	if !deadline.IsZero() && time.Until(deadline) <= 0 {
		return 0, net.TCPAddr{}, net.ErrDeadlineExceeded
	}
	if err := d.waitWhilerxHeld(deadline); err != nil {
		return 0, net.TCPAddr{}, err
	}

	d.sockMu.Lock()
	sock, sid, ok := d.allocTCPSocketLocked(true)
	d.sockMu.Unlock()
	if !ok {
		return 0, net.TCPAddr{}, ErrNoFreeSockets
	}

	var local net.TCPAddr
	if laddr != nil && laddr.Port != 0 {
		local = *laddr
		if err := d.bindTCPSocket(sock, sid, false, local, deadline); err != nil {
			_ = d.SocketClose(uint32(sock))
			return 0, net.TCPAddr{}, err
		}
	} else {
		local.IP = d.localIPv4()
	}

	if err := d.connectTCPSocket(sock, sid, false, 0, *raddr, deadline); err != nil {
		_ = d.SocketClose(uint32(sock))
		return 0, net.TCPAddr{}, err
	}

	return uint32(sock), local, nil
}

// SocketDialTLS opens a ModeNormal TLS socket on the WINC, configures SNI and
// X.509 verification flags, and completes the on-chip TCP + TLS 1.2 handshake.
func (d *Device[SPIT, PinT, CacheT]) SocketDialTLS(network, addr, serverName string, insecureSkipVerify bool, deadline time.Time) (uint32, error) {
	if err := d.checkNormalMode(); err != nil {
		return 0, err
	}
	switch network {
	case "tcp", "tcp4":
	default:
		return 0, errors.New("winc: unsupported TLS network " + network)
	}
	if !deadline.IsZero() && time.Until(deadline) <= 0 {
		return 0, net.ErrDeadlineExceeded
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	port, err := parsePortString(portStr)
	if err != nil {
		return 0, err
	}

	ip, ok := tryParseLiteralIPv4(host)
	if !ok {
		ip, err = d.SocketLookupIPv4(host, deadline)
		if err != nil {
			return 0, err
		}
	}

	if serverName == "" && !ok {
		serverName = host
	}
	if len(serverName) >= maxHostnameSize {
		return 0, ErrBadArgument
	}

	if err := d.waitWhilerxHeld(deadline); err != nil {
		return 0, err
	}

	d.sockMu.Lock()
	sock, sid, allocOK := d.allocTCPSocketLocked(true)
	if allocOK {
		flags := sslFlagActive | sslFlagNoTxCopy
		if insecureSkipVerify {
			flags |= sslFlagBypassX509
		}
		d.tcpSockets[sock].isSSL = true
		d.tcpSockets[sock].sslFlags = flags
		d.tcpSockets[sock].dataOffset = sslTxPacketOffset
	}
	d.sockMu.Unlock()
	if !allocOK {
		return 0, ErrNoFreeSockets
	}

	// 1. Send SOCKET_CMD_SSL_CREATE (tstrSSLSocketCreateCmd, 4 bytes).
	d.ctrlMutex.Lock()
	createCmd := d.ctrlBuf[:4]
	createCmd[0] = byte(sock)
	createCmd[1] = 0
	createCmd[2] = 0
	createCmd[3] = 0
	err = d.hifSend(GroupIP, opSocketSSLCreate, createCmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		_ = d.SocketClose(uint32(sock))
		return 0, err
	}

	// 2. Configure SO_SSL_SNI if serverName is non-empty (tstrSSLSetSockOptCmd, 72 bytes).
	if serverName != "" {
		d.ctrlMutex.Lock()
		optCmd := d.ctrlBuf[:72]
		clear(optCmd)
		optCmd[0] = byte(sock)
		optCmd[1] = soSSLSNI
		binary.LittleEndian.PutUint16(optCmd[2:4], sid)
		binary.LittleEndian.PutUint32(optCmd[4:8], uint32(len(serverName)))
		copy(optCmd[8:8+maxHostnameSize], serverName)
		err = d.hifSend(GroupIP, opSocketSSLSetOpt, optCmd, nil, 0)
		if err == ErrChipMemAlloc {
			err = d.hifSend(GroupIP, opSocketSSLSetOpt|opcodeReqDataPkt, optCmd, nil, 0)
		}
		d.ctrlMutex.Unlock()
		if err != nil {
			_ = d.SocketClose(uint32(sock))
			return 0, err
		}
	}

	// 3. Connect and run on-chip TLS 1.2 handshake.
	d.sockMu.Lock()
	sslFlags := d.tcpSockets[sock].sslFlags
	d.sockMu.Unlock()

	raddr := net.TCPAddr{IP: ip, Port: port}
	if err := d.connectTCPSocket(sock, sid, true, sslFlags, raddr, deadline); err != nil {
		_ = d.SocketClose(uint32(sock))
		return 0, err
	}

	return uint32(sock), nil
}

func (d *Device[SPIT, PinT, CacheT]) connectTCPSocket(sock int8, sid uint16, isSSL bool, sslFlags uint8, raddr net.TCPAddr, deadline time.Time) error {
	d.sockMu.Lock()
	s := &d.tcpSockets[sock]
	s.state = tcpSockConnecting
	s.remote = raddr
	s.opDone = false
	s.opStatus = 0
	d.sockMu.Unlock()

	op := opSocketConnect
	if isSSL {
		op = opSocketSSLConnect
	}

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:12]
	clear(cmd)
	encodeSockAddr(cmd[0:8], raddr.IP, raddr.Port)
	cmd[8] = byte(sock)
	cmd[9] = sslFlags
	binary.LittleEndian.PutUint16(cmd[10:12], sid)
	err := d.hifSend(GroupIP, op, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		return err
	}
	d.irqEvent.Signal()

	if deadline.IsZero() {
		deadline = time.Now().Add(20 * time.Second)
	}
	for {
		waitCh := net.NotifySnapshot()
		d.sockMu.Lock()
		done := d.tcpSockets[sock].opDone
		status := d.tcpSockets[sock].opStatus
		d.sockMu.Unlock()
		if done {
			if status != 0 {
				return sockStatusError(int16(status))
			}
			d.sockMu.Lock()
			d.tcpSockets[sock].state = tcpSockConnected
			if d.tcpSockets[sock].local.IP == ([4]byte{}) {
				d.tcpSockets[sock].local.IP = d.localIPv4()
			}
			d.sockMu.Unlock()
			return nil
		}
		d.irqEvent.Signal()
		if err := net.Wait(waitCh, nil, deadline, nil); err != nil {
			return err
		}
	}
}

// SocketListen binds and listens on a ModeNormal TCP socket.
func (d *Device[SPIT, PinT, CacheT]) SocketListen(laddr *net.TCPAddr) (uint32, net.TCPAddr, error) {
	if err := d.checkNormalMode(); err != nil {
		return 0, net.TCPAddr{}, err
	}
	var bindAddr net.TCPAddr
	if laddr != nil {
		bindAddr = *laddr
	}
	if bindAddr.Port <= 0 || bindAddr.Port > 65535 {
		d.sockMu.Lock()
		bindAddr.Port = d.nextEphemeralPortLocked()
		d.sockMu.Unlock()
	}

	deadline := time.Now().Add(defaultSocketOpTimeout)
	if err := d.waitWhilerxHeld(deadline); err != nil {
		return 0, net.TCPAddr{}, err
	}

	d.sockMu.Lock()
	sock, sid, ok := d.allocTCPSocketLocked(true)
	d.sockMu.Unlock()
	if !ok {
		return 0, net.TCPAddr{}, ErrNoFreeSockets
	}

	if err := d.bindTCPSocket(sock, sid, false, bindAddr, deadline); err != nil {
		_ = d.SocketClose(uint32(sock))
		return 0, net.TCPAddr{}, err
	}

	d.sockMu.Lock()
	d.tcpSockets[sock].state = tcpSockListening
	d.tcpSockets[sock].opDone = false
	d.tcpSockets[sock].opStatus = 0
	d.sockMu.Unlock()

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:4]
	cmd[0] = byte(sock)
	cmd[1] = 4 // backlog
	binary.LittleEndian.PutUint16(cmd[2:4], sid)
	err := d.hifSend(GroupIP, opSocketListen, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		_ = d.SocketClose(uint32(sock))
		return 0, net.TCPAddr{}, err
	}
	d.irqEvent.Signal()

	for {
		waitCh := net.NotifySnapshot()
		d.sockMu.Lock()
		done := d.tcpSockets[sock].opDone
		status := d.tcpSockets[sock].opStatus
		d.sockMu.Unlock()
		if done {
			if status != 0 {
				_ = d.SocketClose(uint32(sock))
				return 0, net.TCPAddr{}, sockStatusError(int16(status))
			}
			local := bindAddr
			if local.IP == ([4]byte{}) {
				local.IP = d.localIPv4()
			}
			d.sockMu.Lock()
			d.tcpSockets[sock].state = tcpSockListenReady
			d.tcpSockets[sock].local = local
			d.sockMu.Unlock()
			return uint32(sock), local, nil
		}
		d.irqEvent.Signal()
		if err := net.Wait(waitCh, nil, deadline, nil); err != nil {
			_ = d.SocketClose(uint32(sock))
			return 0, net.TCPAddr{}, err
		}
	}
}

// SocketAccept pops one firmware-accepted TCP client socket from lh's accept
// queue, or returns net.ErrWouldBlock if none is queued.
func (d *Device[SPIT, PinT, CacheT]) SocketAccept(lh uint32, deadline time.Time) (uint32, net.TCPAddr, net.TCPAddr, error) {
	_ = deadline
	if err := d.checkNormalMode(); err != nil {
		return 0, net.TCPAddr{}, net.TCPAddr{}, err
	}
	if lh >= maxTCPSockets {
		return 0, net.TCPAddr{}, net.TCPAddr{}, net.ErrClosed
	}

	d.sockMu.Lock()
	ls := &d.tcpSockets[lh]
	if !ls.inUse || ls.state != tcpSockListenReady {
		d.sockMu.Unlock()
		return 0, net.TCPAddr{}, net.TCPAddr{}, net.ErrClosed
	}
	if ls.acceptCnt == 0 {
		d.sockMu.Unlock()
		d.irqEvent.Signal()
		return 0, net.TCPAddr{}, net.TCPAddr{}, net.ErrWouldBlock
	}
	csock := ls.acceptQ[ls.acceptHead]
	ls.acceptHead = (ls.acceptHead + 1) % maxTCPSockets
	ls.acceptCnt--
	cs := &d.tcpSockets[csock]
	local := cs.local
	remote := cs.remote
	d.sockMu.Unlock()

	return uint32(csock), local, remote, nil
}

// SocketRead copies received TCP or TLS bytes directly from the WINC's HIF DMA
// buffer into b, or arms a firmware recv and returns net.ErrWouldBlock.
func (d *Device[SPIT, PinT, CacheT]) SocketRead(h uint32, b []byte, deadline time.Time) (int, error) {
	_ = deadline
	if err := d.checkNormalMode(); err != nil {
		return 0, err
	}
	if h >= maxTCPSockets {
		return 0, net.ErrClosed
	}
	sock := int8(h)

	// 1. Drain directly from a held WINC HIF RX buffer if data is ready for sock.
	d.hifMutex.Lock()
	if d.rxHeld && d.rxHeldSock == sock && d.rxHeldRem > 0 {
		toRead := len(b)
		if toRead > int(d.rxHeldRem) {
			toRead = int(d.rxHeldRem)
		}
		done := uint16(toRead) >= d.rxHeldRem
		err := d.hifReceiveLocked(d.rxHeldAddr, b[:toRead], done)
		d.rxHeldAddr += uint32(toRead)
		d.rxHeldRem -= uint16(toRead)
		if done || err != nil {
			if d.rxDone != 0 {
				_ = d.setRxDoneLocked()
			}
			_ = d.chipSleepLocked()
			d.rxHeld = false
			d.rxHeldSock = -1
			d.rxHeldAddr = 0
			d.rxHeldRem = 0
			d.irqEvent.Signal()
		}
		d.hifMutex.Unlock()
		if err != nil {
			return 0, err
		}
		return toRead, nil
	}
	otherHeld := d.rxHeld
	d.hifMutex.Unlock()

	d.sockMu.Lock()
	s := &d.tcpSockets[sock]
	if !s.inUse || s.state != tcpSockConnected {
		d.sockMu.Unlock()
		return 0, net.ErrClosed
	}
	if s.rxErr != nil {
		err := s.rxErr
		d.sockMu.Unlock()
		return 0, err
	}
	if s.eof {
		d.sockMu.Unlock()
		return 0, io.EOF
	}
	if s.recvPending || otherHeld {
		d.sockMu.Unlock()
		d.irqEvent.Signal()
		return 0, net.ErrWouldBlock
	}
	s.recvPending = true
	sid := s.sessionID
	isSSL := s.isSSL
	d.sockMu.Unlock()

	op := opSocketRecv
	if isSSL {
		op = opSocketSSLRecv
	}

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:8]
	binary.LittleEndian.PutUint32(cmd[0:4], 0xFFFFFFFF) // indefinite firmware wait; Go enforces deadline
	cmd[4] = byte(sock)
	cmd[5] = 0
	binary.LittleEndian.PutUint16(cmd[6:8], sid)
	err := d.hifSend(GroupIP, op, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		d.sockMu.Lock()
		d.tcpSockets[sock].recvPending = false
		d.sockMu.Unlock()
		if err == ErrChipMemAlloc {
			d.irqEvent.Signal()
			return 0, net.ErrWouldBlock
		}
		return 0, err
	}

	d.irqEvent.Signal()
	return 0, net.ErrWouldBlock
}

// SocketWrite transmits a chunk of at most 1400 bytes over a TCP or TLS socket.
func (d *Device[SPIT, PinT, CacheT]) SocketWrite(h uint32, b []byte, deadline time.Time) (int, error) {
	if err := d.checkNormalMode(); err != nil {
		return 0, err
	}
	if h >= maxTCPSockets {
		return 0, net.ErrClosed
	}
	if len(b) == 0 {
		return 0, nil
	}
	sock := int8(h)

	d.sockMu.Lock()
	s := &d.tcpSockets[sock]
	if !s.inUse || s.state != tcpSockConnected {
		d.sockMu.Unlock()
		return 0, net.ErrClosed
	}
	if s.rxErr != nil {
		err := s.rxErr
		d.sockMu.Unlock()
		return 0, err
	}
	if s.eof {
		d.sockMu.Unlock()
		return 0, net.ErrClosed
	}
	sid := s.sessionID
	isSSL := s.isSSL
	dataOffset := s.dataOffset
	d.sockMu.Unlock()

	chunk := b
	if len(chunk) > maxSocketSendChunk {
		chunk = chunk[:maxSocketSendChunk]
	}

	op := opSocketSend
	if isSSL {
		op = opSocketSSLSend
	}

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:16]
	clear(cmd)
	cmd[0] = byte(sock)
	binary.LittleEndian.PutUint16(cmd[2:4], uint16(len(chunk)))
	binary.LittleEndian.PutUint16(cmd[12:14], sid)
	err := d.hifSend(GroupIP, op|opcodeReqDataPkt, cmd, chunk, dataOffset)
	d.ctrlMutex.Unlock()
	if err != nil {
		if err == ErrChipMemAlloc {
			d.irqEvent.Signal()
			return 0, net.ErrWouldBlock
		}
		return 0, err
	}
	d.irqEvent.Signal()
	return len(chunk), nil
}

// SocketClose closes a ModeNormal TCP or TLS socket and releases any held HIF
// RX window belonging to it.
func (d *Device[SPIT, PinT, CacheT]) SocketClose(h uint32) error {
	if !d.initialized || d.mode != ModeNormal {
		return nil
	}
	if h >= maxTCPSockets {
		return net.ErrClosed
	}
	sock := int8(h)

	d.releaseHeldRxForSocket(sock)

	d.sockMu.Lock()
	s := d.tcpSockets[sock]
	if !s.inUse {
		d.sockMu.Unlock()
		return nil
	}
	d.tcpSockets[sock] = wincTCPSocket{}
	d.sockMu.Unlock()

	op := opSocketClose
	if s.isSSL {
		op = opSocketSSLClose
	}

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:4]
	cmd[0] = byte(sock)
	cmd[1] = 0
	binary.LittleEndian.PutUint16(cmd[2:4], s.sessionID)
	err := d.hifSend(GroupIP, op, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	d.irqEvent.Signal()
	netNotify()
	return err
}

func (d *Device[SPIT, PinT, CacheT]) releaseHeldRxForSocket(sock int8) {
	d.hifMutex.Lock()
	if d.rxHeld && d.rxHeldSock == sock {
		if d.rxDone != 0 {
			_ = d.setRxDoneLocked()
		}
		_ = d.chipSleepLocked()
		d.rxHeld = false
		d.rxHeldSock = -1
		d.rxHeldAddr = 0
		d.rxHeldRem = 0
		d.irqEvent.Signal()
	}
	d.hifMutex.Unlock()
}

// SocketUDPOpen opens and binds a ModeNormal UDP socket (WINC socket IDs 7..10).
func (d *Device[SPIT, PinT, CacheT]) SocketUDPOpen(raddr, laddr *net.UDPAddr) (uint32, net.UDPAddr, error) {
	if err := d.checkNormalMode(); err != nil {
		return 0, net.UDPAddr{}, err
	}
	deadline := time.Now().Add(defaultSocketOpTimeout)
	if err := d.waitWhilerxHeld(deadline); err != nil {
		return 0, net.UDPAddr{}, err
	}

	d.sockMu.Lock()
	sock, sid, ok := d.allocUDPSocketLocked()
	var bindAddr net.UDPAddr
	if laddr != nil {
		bindAddr = *laddr
	}
	if bindAddr.Port <= 0 || bindAddr.Port > 65535 {
		bindAddr.Port = d.nextEphemeralPortLocked()
	}
	if ok {
		u := &d.udpSockets[sock-maxTCPSockets]
		u.binding = true
		u.opDone = false
		u.opStatus = 0
		if raddr != nil {
			u.remote = *raddr
			u.hasRemote = true
		}
	}
	d.sockMu.Unlock()
	if !ok {
		return 0, net.UDPAddr{}, ErrNoFreeSockets
	}

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:12]
	clear(cmd)
	encodeSockAddr(cmd[0:8], bindAddr.IP, bindAddr.Port)
	cmd[8] = byte(sock)
	binary.LittleEndian.PutUint16(cmd[10:12], sid)
	err := d.hifSend(GroupIP, opSocketBind, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		_ = d.SocketUDPClose(uint32(sock))
		return 0, net.UDPAddr{}, err
	}
	d.irqEvent.Signal()

	for {
		waitCh := net.NotifySnapshot()
		d.sockMu.Lock()
		u := &d.udpSockets[sock-maxTCPSockets]
		done := u.opDone
		status := u.opStatus
		d.sockMu.Unlock()
		if done {
			if status != 0 {
				_ = d.SocketUDPClose(uint32(sock))
				return 0, net.UDPAddr{}, sockStatusError(int16(status))
			}
			local := bindAddr
			if local.IP == ([4]byte{}) {
				local.IP = d.localIPv4()
			}
			d.sockMu.Lock()
			u := &d.udpSockets[sock-maxTCPSockets]
			u.binding = false
			u.bound = true
			u.local = local
			d.sockMu.Unlock()
			return uint32(sock), local, nil
		}
		d.irqEvent.Signal()
		if err := net.Wait(waitCh, nil, deadline, nil); err != nil {
			_ = d.SocketUDPClose(uint32(sock))
			return 0, net.UDPAddr{}, err
		}
	}
}

// SocketUDPReadFrom copies one received UDP datagram directly from the WINC
// into b, or arms recvfrom and returns net.ErrWouldBlock.
func (d *Device[SPIT, PinT, CacheT]) SocketUDPReadFrom(h uint32, b []byte, deadline time.Time) (int, net.UDPAddr, error) {
	_ = deadline
	if err := d.checkNormalMode(); err != nil {
		return 0, net.UDPAddr{}, err
	}
	if h < maxTCPSockets || h >= maxTCPSockets+maxUDPSockets {
		return 0, net.UDPAddr{}, net.ErrClosed
	}
	sock := int8(h)
	uIdx := sock - maxTCPSockets

	d.hifMutex.Lock()
	if d.rxHeld && d.rxHeldSock == sock && d.rxHeldRem > 0 {
		toRead := len(b)
		if toRead > int(d.rxHeldRem) {
			toRead = int(d.rxHeldRem)
		}
		var err error
		if toRead > 0 {
			err = d.hifReceiveLocked(d.rxHeldAddr, b[:toRead], uint16(toRead) >= d.rxHeldRem)
		}
		if d.rxDone != 0 {
			_ = d.setRxDoneLocked()
		}
		_ = d.chipSleepLocked()
		d.rxHeld = false
		d.rxHeldSock = -1
		d.rxHeldAddr = 0
		d.rxHeldRem = 0
		d.irqEvent.Signal()
		d.hifMutex.Unlock()

		d.sockMu.Lock()
		from := d.udpSockets[uIdx].lastFrom
		d.sockMu.Unlock()
		if err != nil {
			return 0, net.UDPAddr{}, err
		}
		return toRead, from, nil
	}
	otherHeld := d.rxHeld
	d.hifMutex.Unlock()

	d.sockMu.Lock()
	u := &d.udpSockets[uIdx]
	if !u.inUse || !u.bound {
		d.sockMu.Unlock()
		return 0, net.UDPAddr{}, net.ErrClosed
	}
	if u.rxErr != nil {
		err := u.rxErr
		d.sockMu.Unlock()
		return 0, net.UDPAddr{}, err
	}
	if u.recvPending || otherHeld {
		d.sockMu.Unlock()
		d.irqEvent.Signal()
		return 0, net.UDPAddr{}, net.ErrWouldBlock
	}
	u.recvPending = true
	sid := u.sessionID
	d.sockMu.Unlock()

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:8]
	binary.LittleEndian.PutUint32(cmd[0:4], 0xFFFFFFFF)
	cmd[4] = byte(sock)
	cmd[5] = 0
	binary.LittleEndian.PutUint16(cmd[6:8], sid)
	err := d.hifSend(GroupIP, opSocketRecvFrom, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		d.sockMu.Lock()
		d.udpSockets[uIdx].recvPending = false
		d.sockMu.Unlock()
		if err == ErrChipMemAlloc {
			d.irqEvent.Signal()
			return 0, net.UDPAddr{}, net.ErrWouldBlock
		}
		return 0, net.UDPAddr{}, err
	}

	d.irqEvent.Signal()
	return 0, net.UDPAddr{}, net.ErrWouldBlock
}

// SocketUDPWriteTo transmits a UDP datagram (up to 1400 bytes) to the given
// remote UDP address.
func (d *Device[SPIT, PinT, CacheT]) SocketUDPWriteTo(h uint32, b []byte, to *net.UDPAddr, deadline time.Time) (int, error) {
	_ = deadline
	if err := d.checkNormalMode(); err != nil {
		return 0, err
	}
	if h < maxTCPSockets || h >= maxTCPSockets+maxUDPSockets {
		return 0, net.ErrClosed
	}
	if to == nil {
		return 0, ErrBadArgument
	}
	if len(b) > maxSocketSendChunk {
		return 0, ErrMessageTooLong
	}
	sock := int8(h)
	uIdx := sock - maxTCPSockets

	d.sockMu.Lock()
	u := &d.udpSockets[uIdx]
	if !u.inUse || !u.bound {
		d.sockMu.Unlock()
		return 0, net.ErrClosed
	}
	sid := u.sessionID
	d.sockMu.Unlock()

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:16]
	clear(cmd)
	cmd[0] = byte(sock)
	binary.LittleEndian.PutUint16(cmd[2:4], uint16(len(b)))
	encodeSockAddr(cmd[4:12], to.IP, to.Port)
	binary.LittleEndian.PutUint16(cmd[12:14], sid)
	err := d.hifSend(GroupIP, opSocketSendTo|opcodeReqDataPkt, cmd, b, udpTxPacketOffset)
	d.ctrlMutex.Unlock()
	if err != nil {
		if err == ErrChipMemAlloc {
			d.irqEvent.Signal()
			return 0, net.ErrWouldBlock
		}
		return 0, err
	}
	d.irqEvent.Signal()
	return len(b), nil
}

// SocketUDPClose closes a ModeNormal UDP socket.
func (d *Device[SPIT, PinT, CacheT]) SocketUDPClose(h uint32) error {
	if !d.initialized || d.mode != ModeNormal {
		return nil
	}
	if h < maxTCPSockets || h >= maxTCPSockets+maxUDPSockets {
		return net.ErrClosed
	}
	sock := int8(h)
	uIdx := sock - maxTCPSockets

	d.releaseHeldRxForSocket(sock)

	d.sockMu.Lock()
	u := d.udpSockets[uIdx]
	if !u.inUse {
		d.sockMu.Unlock()
		return nil
	}
	d.udpSockets[uIdx] = wincUDPSocket{}
	d.sockMu.Unlock()

	d.ctrlMutex.Lock()
	cmd := d.ctrlBuf[:4]
	cmd[0] = byte(sock)
	cmd[1] = 0
	binary.LittleEndian.PutUint16(cmd[2:4], u.sessionID)
	err := d.hifSend(GroupIP, opSocketClose, cmd, nil, 0)
	d.ctrlMutex.Unlock()
	d.irqEvent.Signal()
	netNotify()
	return err
}

// SocketLookupIPv4 resolves hostname using the WINC's built-in DNS resolver.
func (d *Device[SPIT, PinT, CacheT]) SocketLookupIPv4(name string, deadline time.Time) ([4]byte, error) {
	if err := d.checkNormalMode(); err != nil {
		return [4]byte{}, err
	}
	if len(name) == 0 || len(name) >= maxHostnameSize {
		return [4]byte{}, net.ErrDNSFailed
	}
	if ip, ok := tryParseLiteralIPv4(name); ok {
		return ip, nil
	}
	if deadline.IsZero() {
		deadline = time.Now().Add(defaultSocketOpTimeout)
	}
	if time.Until(deadline) <= 0 {
		return [4]byte{}, net.ErrDNSTimeout
	}

	d.dnsMu.Lock()
	defer d.dnsMu.Unlock()

	if err := d.waitWhilerxHeld(deadline); err != nil {
		return [4]byte{}, net.ErrDNSTimeout
	}

	d.sockMu.Lock()
	d.dnsDone = false
	d.dnsIP = [4]byte{}
	d.sockMu.Unlock()

	d.ctrlMutex.Lock()
	buf := d.ctrlBuf[:len(name)+1]
	copy(buf, name)
	buf[len(name)] = 0
	err := d.hifSend(GroupIP, opSocketDNSResolve, buf, nil, 0)
	d.ctrlMutex.Unlock()
	if err != nil {
		return [4]byte{}, err
	}
	d.irqEvent.Signal()

	for {
		waitCh := net.NotifySnapshot()
		d.sockMu.Lock()
		done := d.dnsDone
		ip := d.dnsIP
		d.sockMu.Unlock()
		if done {
			if ip == ([4]byte{}) {
				return [4]byte{}, net.ErrDNSNotFound
			}
			return ip, nil
		}
		d.irqEvent.Signal()
		if err := net.Wait(waitCh, nil, deadline, nil); err != nil {
			return [4]byte{}, net.ErrDNSTimeout
		}
	}
}

// handleIPPacketLocked dispatches incoming GroupIP HIF responses under hifMutex.
func (d *Device[SPIT, PinT, CacheT]) handleIPPacketLocked(opcode OpcodeID, size uint16, addr uint32) error {
	switch opcode {
	case opSocketBind, opSocketSSLBind:
		// tstrBindReply: sock(1), s8Status(1), u16SessionID(2).
		if size < 4 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		sock := int8(buf[0])
		status := int8(buf[1])
		sid := binary.LittleEndian.Uint16(buf[2:4])

		d.sockMu.Lock()
		if sock >= 0 && int(sock) < maxTCPSockets {
			s := &d.tcpSockets[sock]
			if s.inUse && s.sessionID == sid {
				s.opStatus = status
				s.opDone = true
			}
		} else if int(sock) >= maxTCPSockets && int(sock) < maxTCPSockets+maxUDPSockets {
			u := &d.udpSockets[sock-maxTCPSockets]
			if u.inUse && u.sessionID == sid {
				u.opStatus = status
				u.opDone = true
			}
		}
		d.sockMu.Unlock()
		d.pollCb.notifyNet = true
		return nil

	case opSocketListen:
		// tstrListenReply: sock(1), s8Status(1), u16SessionID(2).
		if size < 4 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		sock := int8(buf[0])
		status := int8(buf[1])
		sid := binary.LittleEndian.Uint16(buf[2:4])

		d.sockMu.Lock()
		if sock >= 0 && int(sock) < maxTCPSockets {
			s := &d.tcpSockets[sock]
			if s.inUse && s.sessionID == sid {
				s.opStatus = status
				s.opDone = true
			}
		}
		d.sockMu.Unlock()
		d.pollCb.notifyNet = true
		return nil

	case opSocketAccept:
		// tstrAcceptReply: strAddr(8), sListenSock(1), sConnectedSock(1), u16AppDataOffset(2) = 12 bytes.
		if size < 12 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:12]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		rip, rport := decodeSockAddr(buf[0:8])
		lsock := int8(buf[8])
		csock := int8(buf[9])
		appOff := binary.LittleEndian.Uint16(buf[10:12])

		d.sockMu.Lock()
		if lsock >= 0 && int(lsock) < maxTCPSockets && csock >= 0 && int(csock) < maxTCPSockets {
			ls := &d.tcpSockets[lsock]
			if ls.inUse && ls.state == tcpSockListenReady && int(ls.acceptCnt) < maxTCPSockets {
				sid := d.nextSessionLocked()
				dataOff := uint16(tcpTxPacketOffset)
				if ls.isSSL {
					dataOff = sslTxPacketOffset
					if appOff >= hifHeaderOffset+16 {
						dataOff = appOff - hifHeaderOffset
					}
				}
				d.tcpSockets[csock] = wincTCPSocket{
					inUse:      true,
					isSSL:      ls.isSSL,
					sslFlags:   ls.sslFlags,
					state:      tcpSockConnected,
					sessionID:  sid,
					dataOffset: dataOff,
					local:      ls.local,
					remote:     net.TCPAddr{IP: rip, Port: rport},
				}
				tail := (ls.acceptHead + ls.acceptCnt) % maxTCPSockets
				ls.acceptQ[tail] = csock
				ls.acceptCnt++
			}
		}
		d.sockMu.Unlock()
		d.pollCb.notifyNet = true
		return nil

	case opSocketConnect, opSocketSSLConnect:
		// tstrConnectReply: sock(1), s8Error(1), u16AppDataOffset(2).
		if size < 4 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:4]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		sock := int8(buf[0])
		s8Err := int8(buf[1])
		appOff := binary.LittleEndian.Uint16(buf[2:4])

		d.sockMu.Lock()
		if sock >= 0 && int(sock) < maxTCPSockets {
			s := &d.tcpSockets[sock]
			if s.inUse && s.state == tcpSockConnecting {
				if s.isSSL && s8Err == 0 && appOff >= hifHeaderOffset+16 {
					s.dataOffset = appOff - hifHeaderOffset
				}
				s.opStatus = s8Err
				s.opDone = true
			}
		}
		d.sockMu.Unlock()
		d.pollCb.notifyNet = true
		return nil

	case opSocketSend, opSocketSendTo, opSocketSSLSend:
		// tstrSendReply: sock(1), void(1), s16SentBytes(2), u16SessionID(2), void(2) = 8 bytes.
		if size < 6 {
			return d.setRxDoneLocked()
		}
		rxLen := uint16(8)
		if size < rxLen {
			rxLen = size
		}
		buf := d.rxScratch[:rxLen]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		sock := int8(buf[0])
		sent := int16(binary.LittleEndian.Uint16(buf[2:4]))
		sid := binary.LittleEndian.Uint16(buf[4:6])

		d.sockMu.Lock()
		if sock >= 0 && int(sock) < maxTCPSockets {
			s := &d.tcpSockets[sock]
			if s.inUse && s.sessionID == sid {
				if sent < 0 && sent != sockErrBufferFull {
					s.rxErr = sockStatusError(sent)
				}
			}
		}
		d.sockMu.Unlock()
		d.pollCb.notifyNet = true
		return nil

	case opSocketRecv, opSocketRecvFrom, opSocketSSLRecv:
		// tstrRecvReply: strRemoteAddr(8), s16RecvStatus(2), u16DataOffset(2), sock(1), void(1), u16SessionID(2) = 16 bytes.
		if size < 16 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:16]
		if err := d.hifReceiveLocked(addr, buf, false); err != nil {
			return err
		}
		rip, rport := decodeSockAddr(buf[0:8])
		status := int16(binary.LittleEndian.Uint16(buf[8:10]))
		dataOff := binary.LittleEndian.Uint16(buf[10:12])
		sock := int8(buf[12])
		sid := binary.LittleEndian.Uint16(buf[14:16])

		holdPayload := false
		d.sockMu.Lock()
		if sock >= 0 && int(sock) < maxTCPSockets {
			s := &d.tcpSockets[sock]
			if s.inUse && s.sessionID == sid {
				s.recvPending = false
				if status > 0 && addr+uint32(dataOff)+uint32(status) <= d.rxAddr+d.rxSize {
					holdPayload = true
				} else if status == 0 || status == sockErrConnAborted {
					s.eof = true
				} else if status != sockErrTimeout {
					s.rxErr = sockStatusError(status)
				}
			}
		} else if int(sock) >= maxTCPSockets && int(sock) < maxTCPSockets+maxUDPSockets {
			u := &d.udpSockets[sock-maxTCPSockets]
			if u.inUse && u.sessionID == sid {
				u.recvPending = false
				if status > 0 && addr+uint32(dataOff)+uint32(status) <= d.rxAddr+d.rxSize {
					u.lastFrom = net.UDPAddr{IP: rip, Port: rport}
					holdPayload = true
				} else if status != sockErrTimeout && status < 0 {
					u.rxErr = sockStatusError(status)
				}
			}
		}
		d.sockMu.Unlock()

		if holdPayload {
			d.rxHeld = true
			d.rxHeldSock = sock
			d.rxHeldAddr = addr + uint32(dataOff)
			d.rxHeldRem = uint16(status)
		} else {
			if err := d.setRxDoneLocked(); err != nil {
				return err
			}
		}
		d.pollCb.notifyNet = true
		return nil

	case opSocketDNSResolve:
		// tstrDnsReply: acHostName[64], u32HostIP(4) = 68 bytes.
		if size < 68 {
			return d.setRxDoneLocked()
		}
		buf := d.rxScratch[:68]
		if err := d.hifReceiveLocked(addr, buf, true); err != nil {
			return err
		}
		d.sockMu.Lock()
		d.dnsIP = [4]byte{buf[64], buf[65], buf[66], buf[67]}
		d.dnsDone = true
		d.sockMu.Unlock()
		d.pollCb.notifyNet = true
		return nil

	default:
		return d.setRxDoneLocked()
	}
}

func parsePortString(s string) (int, error) {
	if len(s) == 0 {
		return 0, ErrBadArgument
	}
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, ErrBadArgument
		}
		n = n*10 + int(c-'0')
		if n > 65535 {
			return 0, ErrBadArgument
		}
	}
	if n <= 0 {
		return 0, ErrBadArgument
	}
	return n, nil
}

func tryParseLiteralIPv4(s string) ([4]byte, bool) {
	var ip [4]byte
	octet := 0
	idx := 0
	hasDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			octet = octet*10 + int(c-'0')
			if octet > 255 {
				return ip, false
			}
			hasDigit = true
		} else if c == '.' {
			if !hasDigit || idx >= 3 {
				return ip, false
			}
			ip[idx] = byte(octet)
			idx++
			octet = 0
			hasDigit = false
		} else {
			return ip, false
		}
	}
	if !hasDigit || idx != 3 {
		return ip, false
	}
	ip[3] = byte(octet)
	return ip, true
}
