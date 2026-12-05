package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/goairix/app/internal/infrastructure/server"
)

func TestListenerRegistrationLifecycle(t *testing.T) {
	for _, phase := range []string{"before-ready", "during-publication", "after-publication"} {
		t.Run(phase, func(t *testing.T) {
			l, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			exit := errors.New("serve failed")
			stop := make(chan struct{})
			proc := server.Serve(l, func(l net.Listener) error {
				if phase == "before-ready" {
					return exit
				}
				go func() {
					<-stop
					_ = l.Close()
				}()
				c, e := l.Accept()
				if e == nil {
					_ = c.Close()
				}
				return exit
			})
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			published := false
			err := publishWhenReady(ctx, cancel, "HTTP", proc, func(ctx context.Context) error {
				published = true
				if phase == "during-publication" {
					close(stop)
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			})
			if phase == "after-publication" {
				if err != nil {
					t.Fatal(err)
				}
				close(stop)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
				t.Fatal("Serve failure not propagated")
			}
			if !errors.Is(context.Cause(ctx), exit) || published != (phase != "before-ready") {
				t.Fatalf("cause %v, published %v", context.Cause(ctx), published)
			}
		})
	}
}

func TestShutdownDrainsInflightAfterWithdrawal(t *testing.T) {
	for _, outage := range []bool{false, true} {
		t.Run(fmt.Sprintf("etcd_offline_%t", outage), func(t *testing.T) {
			entered, finish := make(chan struct{}), make(chan struct{})
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(entered)
				<-finish
				w.WriteHeader(http.StatusOK)
			}))
			defer httpServer.Close()
			reply := make(chan error, 1)
			go func() {
				resp, err := http.Get(httpServer.URL)
				if err == nil {
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						err = fmt.Errorf("response %d", resp.StatusCode)
					}
				}
				reply <- err
			}()
			<-entered
			var withdrawn bool
			phase := drainingEndpoint{stop: func(ctx context.Context) error {
				if !withdrawn {
					t.Error("drain started before withdrawal")
				}
				close(finish)
				return httpServer.Config.Shutdown(ctx)
			}}
			total, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
			defer cancel()
			withdraw := func(ctx context.Context) error {
				withdrawn = true
				if outage {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
			noop := func(context.Context) error { return nil }
			err := shutdown(total, []server.Server{phase}, withdraw, noop, noop)
			if errors.Is(err, context.DeadlineExceeded) != outage || total.Err() != nil {
				t.Fatalf("shutdown %v, total %v", err, total.Err())
			}
			if err := <-reply; err != nil {
				t.Fatal(err)
			}
		})
	}
}

type drainingEndpoint struct {
	server.Server
	stop func(context.Context) error
}

func (d drainingEndpoint) Stop(ctx context.Context) error { return d.stop(ctx) }

func (d drainingEndpoint) Name() string { return "HTTP" }
