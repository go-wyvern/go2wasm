//go:build ignore

// The network is private to one instance. A loopback listener pairs the
// two endpoints of a synchronous net.Pipe. No host socket or DNS is used.
package net

import (
	"errors"
	"strings"
	"sync"
)

var ErrClosed = errors.New("use of closed network connection")

func (e *OpError) Timeout() bool {
	t, ok := e.Err.(interface{ Timeout() bool })
	return ok && t.Timeout()
}

func (e *OpError) Temporary() bool {
	t, ok := e.Err.(interface{ Temporary() bool })
	return ok && t.Temporary()
}

// ResolveTCPAddr accepts numeric ports, IP literals and localhost.
func ResolveTCPAddr(network, address string) (*TCPAddr, error) {
	switch network {
	case "", "tcp", "tcp4", "tcp6":
	default:
		return nil, UnknownNetworkError(network)
	}
	if address == "" {
		return &TCPAddr{}, nil
	}
	host, service, err := SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, lookup := parsePort(service)
	if lookup || port < 0 || port > 65535 {
		return nil, &AddrError{Err: "invalid port", Addr: service}
	}
	a := &TCPAddr{Port: port}
	if host == "" {
		return a, nil
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
		if network == "tcp6" {
			host = "::1"
		}
	}
	host, a.Zone = splitHostZone(host)
	a.IP = ParseIP(host)
	if a.IP == nil {
		return nil, errors.ErrUnsupported
	}
	if v4 := a.IP.To4() != nil; v4 && (a.Zone != "" || network == "tcp6") || !v4 && network == "tcp4" {
		return nil, &AddrError{Err: "no suitable address found", Addr: host}
	}
	return a, nil
}

func loopback(network, address string) (*TCPAddr, error) {
	if network == "" {
		return nil, UnknownNetworkError(network)
	}
	a, err := ResolveTCPAddr(network, address)
	if err != nil {
		return nil, err
	}
	if len(a.IP) == 0 || a.IP.IsUnspecified() {
		if network == "tcp6" || len(a.IP) != 0 && a.IP.To4() == nil {
			a.IP = copyIP(IPv6loopback)
		} else {
			a.IP = IPv4(127, 0, 0, 1)
		}
	}
	if !a.IP.IsLoopback() {
		return nil, errors.ErrUnsupported
	}
	return a, nil
}

type localConn struct {
	Conn
	local, remote *TCPAddr
}

func (c *localConn) LocalAddr() Addr  { return c.local }
func (c *localConn) RemoteAddr() Addr { return c.remote }

type localListener struct {
	addr    *TCPAddr
	pending chan Conn
}

var (
	networkMu sync.Mutex
	listeners = make(map[string]*localListener)
	nextPort  int
)

// Caller holds networkMu. Reserve only a listener's address, allowing
// the same numeric port on different IP addresses.
func ephemeral(ip IP, zone string) (*TCPAddr, error) {
	const ports = 16384
	for range ports {
		a := &TCPAddr{IP: ip, Zone: zone, Port: 49152 + nextPort}
		nextPort = (nextPort + 1) % ports
		if listeners[a.String()] == nil {
			return a, nil
		}
	}
	return nil, errors.New("no free loopback port")
}

func Listen(network, address string) (Listener, error) {
	a, err := loopback(network, address)
	if err != nil {
		return nil, &OpError{Op: "listen", Net: network, Err: err}
	}
	networkMu.Lock()
	defer networkMu.Unlock()
	if a.Port == 0 {
		a, err = ephemeral(a.IP, a.Zone)
		if err != nil {
			return nil, &OpError{Op: "listen", Net: network, Err: err}
		}
	}
	key := a.String()
	if listeners[key] != nil {
		return nil, &OpError{Op: "listen", Net: network, Addr: a, Err: errors.New("address already in use")}
	}
	l := &localListener{addr: a, pending: make(chan Conn, 128)}
	listeners[key] = l
	return l, nil
}

func (l *localListener) Addr() Addr { return l.addr }

func (l *localListener) Accept() (Conn, error) {
	c, ok := <-l.pending
	if !ok {
		return nil, &OpError{Op: "accept", Net: "tcp", Addr: l.addr, Err: ErrClosed}
	}
	return c, nil
}

func (l *localListener) Close() error {
	networkMu.Lock()
	key := l.addr.String()
	if listeners[key] != l {
		networkMu.Unlock()
		return ErrClosed
	}
	delete(listeners, key)
	close(l.pending)
	networkMu.Unlock()
	for c := range l.pending {
		c.Close()
	}
	return nil
}

func Dial(network, address string) (Conn, error) {
	a, err := loopback(network, address)
	if err != nil {
		return nil, &OpError{Op: "dial", Net: network, Err: err}
	}
	networkMu.Lock()
	defer networkMu.Unlock()
	l := listeners[a.String()]
	if l == nil || len(l.pending) == cap(l.pending) {
		return nil, &OpError{Op: "dial", Net: network, Addr: a, Err: errors.New("connection refused")}
	}
	local, err := ephemeral(a.IP, a.Zone)
	if err != nil {
		return nil, &OpError{Op: "dial", Net: network, Addr: a, Err: err}
	}
	client, server := Pipe()
	l.pending <- &localConn{Conn: server, local: l.addr, remote: local}
	return &localConn{Conn: client, local: local, remote: a}, nil
}
