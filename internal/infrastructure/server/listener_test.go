package server

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestListenerReadinessAndAddress(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{{"127.0.0.1:0", "127.0.0.1"}, {"0.0.0.0:0", "127.0.0.1"}, {"[::]:0", "::1"}} {
		t.Run(tc.listen, func(t *testing.T) {
			ln, err := ListenTCP(tc.listen)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ln.Close() })
			host := netip.MustParseAddr(tc.want)
			addr, err := advertiseAddress(ln.Addr().String(), func(v4 bool) (netip.Addr, error) {
				if v4 != host.Is4() {
					t.Fatal("wrong address family")
				}
				return host, nil
			})
			if err != nil || addr.Addr() != host || int(addr.Port()) != ln.Addr().(*net.TCPAddr).Port {
				t.Fatalf("advertised %v: %v", addr, err)
			}
			enter := make(chan struct{})
			proc := Serve(ln, func(l net.Listener) error {
				<-enter
				c, e := l.Accept()
				if e == nil {
					e = c.Close()
				}
				return e
			})
			select {
			case <-proc.Ready:
				t.Fatal("ready before Accept")
			default:
			}
			close(enter)
			select {
			case <-proc.Ready:
			case <-time.After(time.Second):
				t.Fatal("waited for a client")
			}
			c, e := net.DialTimeout("tcp", addr.String(), time.Second)
			if e != nil {
				t.Fatal(e)
			}
			_ = c.Close()
			<-proc.Done
			if e := proc.Err(); e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestListenerEarlyFailure(t *testing.T) {
	l, e := ListenTCP("127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	p := Serve(l, func(net.Listener) error { return context.Canceled })
	<-p.Done
	if !errors.Is(p.Err(), context.Canceled) {
		t.Fatal(p.Err())
	}
	select {
	case <-p.Ready:
		t.Fatal("failed listener reported ready")
	default:
	}
}
