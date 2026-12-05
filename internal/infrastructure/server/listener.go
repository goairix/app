package server

import (
	"fmt"
	"net"
	"net/netip"
	"sync"

	"github.com/goairix/app/internal/infrastructure/pkg/helper"
)

// Serving reports readiness at the first Accept and termination when Serve returns.
type Serving struct {
	Ready <-chan struct{} // Closed after handlers are installed and Accept begins.
	Done  <-chan struct{} // Closed on all exit paths, including startup failure.
	err   error           // Published by closing Done.
}

// Err is safe to read after Done is closed.
func (p *Serving) Err() error { return p.err }

type readyListener struct {
	net.Listener
	once  sync.Once
	ready chan struct{}
}

func (l *readyListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.ready) })
	return l.Listener.Accept()
}

// Serve takes ownership of the listener and exposes the same socket's readiness.
func Serve(l net.Listener, serve func(net.Listener) error) *Serving {
	ready, done := make(chan struct{}), make(chan struct{})
	p := &Serving{Ready: ready, Done: done}
	go func() {
		p.err = serve(&readyListener{Listener: l, ready: ready})
		_ = l.Close()
		close(done)
	}()
	return p
}

// ListenTCP preserves the requested wildcard family for publication.
func ListenTCP(address string) (net.Listener, error) {
	network := "tcp"
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	switch host {
	case "0.0.0.0":
		network = "tcp4"
	case "::":
		network = "tcp6"
	}
	return net.Listen(network, address)
}

// AdvertiseAddress returns the actual bound port and a concrete reachable host.
func AdvertiseAddress(bound string) (string, error) {
	addr, err := advertiseAddress(bound, outboundAddress)
	if err != nil {
		return "", err
	}
	return addr.String(), nil
}

func advertiseAddress(bound string, selectHost func(bool) (netip.Addr, error)) (netip.AddrPort, error) {
	address, err := netip.ParseAddrPort(bound)
	if err != nil {
		return netip.AddrPort{}, err
	}
	ip := address.Addr().Unmap()
	if ip.IsUnspecified() {
		ip, err = selectHost(ip.Is4())
		if err != nil {
			return netip.AddrPort{}, err
		}
	}
	if !ip.IsValid() || ip.IsUnspecified() || address.Port() == 0 {
		return netip.AddrPort{}, fmt.Errorf("invalid advertise address for %s", bound)
	}
	return netip.AddrPortFrom(ip, address.Port()), nil
}

func outboundAddress(ipv4 bool) (netip.Addr, error) {
	if ipv4 {
		ip, err := helper.OutboundIP()
		if err != nil {
			return netip.Addr{}, err
		}
		return netip.ParseAddr(ip)
	}
	// IPv6-only listeners must advertise an IPv6 address on an active interface.
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			return netip.Addr{}, err
		}
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err == nil && prefix.Addr().Is6() && prefix.Addr().IsGlobalUnicast() {
				return prefix.Addr(), nil
			}
		}
	}
	return netip.Addr{}, fmt.Errorf("no routable IPv6 address for wildcard listener")
}
