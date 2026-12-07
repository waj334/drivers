// Package tls binds crypto/tls to the ATWINC1500's on-chip TLS 1.2 engine at
// link time. Import it for its side effects alongside a board's WINC netstack
// binding:
//
//	import _ "pkg.si-go.dev/board/adafruit/featherm0wifi/netstack"
//	import _ "pkg.si-go.dev/drivers/microchip/winc/tls"
//
// When imported, all seven tls.impl* entry points resolve to strong definitions
// backed by WINC TLS sockets, and --gc-sections drops mbedTLS even when the
// binary is built with -tags=enable_tls.
//
// crypto/tls.Config field mapping on the WINC1500:
//
//   - ServerName: Sent as the TLS Server Name Indication (SNI) extension and
//     checked against the server certificate when InsecureSkipVerify is false.
//   - InsecureSkipVerify: Enables the WINC firmware option that skips X.509
//     certificate chain and hostname checks.
//   - RootCAs: Not supported; the WINC verifies against the root certificates
//     stored in its own internal flash. Passing a non-nil RootCAs returns
//     crypto/tls.ErrUnsupported.
//   - Certificates / GetClientCertificate / CertStore: Client certificates are
//     not supported; passing them returns crypto/tls.ErrUnsupported.
package tls

import (
	cryptotls "crypto/tls"
	"errors"
	"net"
	"sync"
	"time"
)

const maxWINCTLSConns = 7

var errNotBound = errors.New("winc/tls: WINC device not bound (import board netstack package)")

//sigo:export winc.boundTLSDial
//sigo:linkage weak
func boundTLSDial(network, addr, serverName string, insecureSkipVerify bool, deadline time.Time) (uint32, error) {
	_, _, _, _, _ = network, addr, serverName, insecureSkipVerify, deadline
	return 0, errNotBound
}

//sigo:extern stackTCPRead net.stackTCPRead
func stackTCPRead(h uint32, b []byte, deadline time.Time) (int, error)

//sigo:extern stackTCPWrite net.stackTCPWrite
func stackTCPWrite(h uint32, b []byte, deadline time.Time) (int, error)

//sigo:extern stackTCPClose net.stackTCPClose
func stackTCPClose(h uint32) error

//sigo:extern stackWake net.stackWake
func stackWake()

type wincTLSConnState struct {
	active     bool
	serverName string
}

var (
	stateMu   sync.Mutex
	connState [maxWINCTLSConns]wincTLSConnState
)

//sigo:export tls.implDial
func implDial(network, addr string, cfg *cryptotls.Config, deadline time.Time) (uint32, error) {
	var serverName string
	var skipVerify bool
	if cfg != nil {
		if cfg.RootCAs != nil || len(cfg.Certificates) > 0 || cfg.GetClientCertificate != nil || cfg.CertStore != nil {
			return 0, cryptotls.ErrUnsupported
		}
		if cfg.MinVersion > cryptotls.VersionTLS12 {
			return 0, cryptotls.ErrUnsupported
		}
		serverName = cfg.ServerName
		skipVerify = cfg.InsecureSkipVerify
	}

	net.EnsureStartPoll()
	h, err := boundTLSDial(network, addr, serverName, skipVerify, deadline)
	if err != nil {
		return 0, err
	}
	if h < maxWINCTLSConns {
		stateMu.Lock()
		connState[h] = wincTLSConnState{
			active:     true,
			serverName: serverName,
		}
		stateMu.Unlock()
	}
	return h, nil
}

//sigo:export tls.implClient
func implClient(conn net.Conn, cfg *cryptotls.Config) (uint32, error) {
	_, _ = conn, cfg
	return 0, cryptotls.ErrUnsupported
}

//sigo:export tls.implHandshake
func implHandshake(h uint32, deadline time.Time) error {
	_, _ = h, deadline
	return nil
}

//sigo:export tls.implRead
func implRead(h uint32, b []byte, deadline time.Time) (int, error) {
	if len(b) == 0 {
		if !deadline.IsZero() && time.Until(deadline) <= 0 {
			return 0, net.ErrDeadlineExceeded
		}
		return 0, nil
	}
	for {
		if !deadline.IsZero() && time.Until(deadline) <= 0 {
			return 0, net.ErrDeadlineExceeded
		}
		waitCh := net.NotifySnapshot()
		n, err := stackTCPRead(h, b, deadline)
		if n > 0 {
			return n, nil
		}
		if err == net.ErrWouldBlock {
			stackWake()
			if werr := net.Wait(waitCh, nil, deadline, nil); werr != nil {
				return 0, werr
			}
			continue
		}
		return 0, err
	}
}

//sigo:export tls.implWrite
func implWrite(h uint32, b []byte, deadline time.Time) (int, error) {
	if len(b) == 0 {
		if !deadline.IsZero() && time.Until(deadline) <= 0 {
			return 0, net.ErrDeadlineExceeded
		}
		return 0, nil
	}
	written := 0
	for written < len(b) {
		if !deadline.IsZero() && time.Until(deadline) <= 0 {
			return written, net.ErrDeadlineExceeded
		}
		waitCh := net.NotifySnapshot()
		n, err := stackTCPWrite(h, b[written:], deadline)
		if n > 0 {
			written += n
		}
		if written >= len(b) && (err == nil || err == net.ErrWouldBlock) {
			return written, nil
		}
		if err == net.ErrWouldBlock || (err == nil && n == 0) {
			stackWake()
			if werr := net.Wait(waitCh, nil, deadline, nil); werr != nil {
				return written, werr
			}
			continue
		}
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

//sigo:export tls.implClose
func implClose(h uint32) error {
	if h < maxWINCTLSConns {
		stateMu.Lock()
		connState[h] = wincTLSConnState{}
		stateMu.Unlock()
	}
	return stackTCPClose(h)
}

//sigo:export tls.implState
func implState(h uint32) cryptotls.ConnectionState {
	if h >= maxWINCTLSConns {
		return cryptotls.ConnectionState{}
	}
	stateMu.Lock()
	st := connState[h]
	stateMu.Unlock()
	if !st.active {
		return cryptotls.ConnectionState{}
	}
	return cryptotls.ConnectionState{
		Version:           cryptotls.VersionTLS12,
		HandshakeComplete: true,
		ServerName:        st.serverName,
	}
}
