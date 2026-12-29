package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/goairix/rpc"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/resolver/manual"

	"github.com/goairix/app/internal/infrastructure/config"
)

type stubRPCClient struct {
	mu     sync.Mutex
	dial   func(name string, opts ...rpc.DialOption) (*grpc.ClientConn, error)
	conns  map[string]*grpc.ClientConn
	closed bool
}

func (c *stubRPCClient) Conn(name string, opts ...rpc.DialOption) (*grpc.ClientConn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, rpc.ErrClientClosed
	}
	if conn, ok := c.conns[name]; ok && conn.GetState() != connectivity.Shutdown {
		return conn, nil
	}
	conn, err := c.dial(name, opts...)
	if err != nil {
		return nil, err
	}
	if c.conns == nil {
		c.conns = make(map[string]*grpc.ClientConn)
	}
	c.conns[name] = conn
	return conn, nil
}

func (c *stubRPCClient) DialAddress(string, ...rpc.DialOption) (*grpc.ClientConn, error) {
	return nil, errors.New("unexpected DialAddress on stub discovery client")
}

func (c *stubRPCClient) Remove(key string) error {
	c.mu.Lock()
	conn := c.conns[key]
	delete(c.conns, key)
	c.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}

func (c *stubRPCClient) Close() error {
	c.mu.Lock()
	c.closed = true
	conns := c.conns
	c.conns = nil
	c.mu.Unlock()
	var errs []error
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

func TestOutboundDiscoveryOwnership(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail=%t", fail), func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Etcd.GRPC.Addr = "127.0.0.1:2379"
			cfg.GRPCClient.Targets = map[string]config.GRPCTarget{}
			for _, name := range []string{"one", "two", "broken"} {
				cfg.GRPCClient.Targets[name] = config.GRPCTarget{
					Mode:        "discovery",
					ServiceName: name,
				}
			}
			var builds, closes int
			var opened []*grpc.ClientConn
			closed := make(chan string, 4)
			fault := errors.New("dial failed")
			discovery := func(_ *config.Config, baseOpts []rpc.ClientOption) (rpc.Client, io.Closer, error) {
				builds++
				dial := func(
					name string,
					opts ...rpc.DialOption,
				) (*grpc.ClientConn, error) {
					if name == "broken" {
						return nil, fault
					}
					b := manual.NewBuilderWithScheme("test")
					b.CloseCallback = func() { closed <- name }
					cli, err := rpc.NewClient(append([]rpc.ClientOption{rpc.WithResolverBuilder(b)}, baseOpts...)...)
					require.NoError(t, err)
					conn, err := cli.Conn(name, opts...)
					require.NoError(t, err)
					conn.Connect()
					opened = append(opened, conn)
					return conn, nil
				}
				closeBackend := func() error {
					closes++
					closed <- "backend"
					return nil
				}
				return &stubRPCClient{dial: dial}, closeFunc(closeBackend), nil
			}
			empty, err := newGRPCClients(cfg, nil, discovery)
			require.NoError(t, err)
			require.NoError(t, empty.Close())
			require.Zero(t, builds)
			names := []string{"one", "one", "two"}
			if fail {
				names = append(names, "broken")
			}
			clients, err := newGRPCClients(cfg, names, discovery)
			if fail {
				require.ErrorIs(t, err, fault)
				require.Nil(t, clients)
			} else {
				require.NoError(t, err)
				require.Equal(t, opened[0], clients.Conn("one"))
				require.NoError(t, clients.Close())
				require.NoError(t, clients.Close())
			}
			require.Len(t, opened, 2)
			require.Equal(t, 1, builds)
			require.Equal(t, 1, closes)
			require.Len(t, closed, 3)
			require.ElementsMatch(
				t,
				[]string{"one", "two"},
				[]string{<-closed, <-closed},
			)
			require.Equal(t, "backend", <-closed)
		})
	}
}

func TestOutboundTracePropagation(t *testing.T) {
	received := make(chan trace.SpanContext, 1)
	capture := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handle grpc.UnaryHandler) (any, error) {
		received <- trace.SpanContextFromContext(ctx)
		return handle(ctx, req)
	}
	handler := otelgrpc.NewServerHandler(otelgrpc.WithPropagators(propagation.TraceContext{}))
	server := grpc.NewServer(grpc.StatsHandler(handler), grpc.UnaryInterceptor(capture))
	healthpb.RegisterHealthServer(server, health.NewServer())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer server.Stop()
	go func() { _ = server.Serve(listener) }()

	cfg := &config.Config{}
	cfg.Etcd.GRPC.Addr = "unused:2379"
	cfg.GRPCClient.Targets = map[string]config.GRPCTarget{
		"fixed":     {Mode: "fixed", Address: listener.Addr().String()},
		"discovery": {Mode: "discovery", ServiceName: "test.Health"},
	}
	//nolint:unparam // A manual resolver has no backend to close.
	discover := func(_ *config.Config, opts []rpc.ClientOption) (rpc.Client, io.Closer, error) {
		builder := manual.NewBuilderWithScheme("test")
		addresses := []resolver.Address{
			{Addr: listener.Addr().String()},
		}
		builder.InitialState(resolver.State{Addresses: addresses})
		cli, err := rpc.NewClient(append([]rpc.ClientOption{rpc.WithResolverBuilder(builder)}, opts...)...)
		if err != nil {
			return nil, nil, err
		}
		return cli, nil, nil
	}
	state, err := trace.ParseTraceState("test=state")
	require.NoError(t, err)
	upstream := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{2},
		TraceFlags: trace.FlagsSampled,
		TraceState: state,
	})
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("monitor=%t", enabled), func(t *testing.T) {
			cfg.Monitor.Enabled = &enabled
			if enabled {
				previous := otel.GetTextMapPropagator()
				otel.SetTextMapPropagator(propagation.TraceContext{})
				t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
			}
			modes := []string{"fixed", "discovery"}
			clients, err := newGRPCClients(cfg, modes, discover)
			require.NoError(t, err)
			defer func() { require.NoError(t, clients.Close()) }()

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ctx = trace.ContextWithSpanContext(ctx, upstream)
			for _, mode := range modes {
				client := healthpb.NewHealthClient(clients.Conn(mode))
				_, err := client.Check(ctx, &healthpb.HealthCheckRequest{}, grpc.WaitForReady(true))
				require.NoError(t, err, mode)
				downstream := <-received
				require.Equal(t, upstream.TraceID(), downstream.TraceID(), mode)
				require.Equal(t, state.String(), downstream.TraceState().String(), mode)
				if enabled {
					require.True(t, downstream.IsSampled(), mode)
				}
			}
		})
	}
}

func TestOutboundZeroConfigDiscovery(t *testing.T) {
	cfg := &config.Config{}
	cfg.Etcd.GRPC.Addr = "127.0.0.1:2379"
	// No grpc_client.targets configured at all.

	var builds, dials, closes int
	closed := make(chan string, 4)
	discover := func(_ *config.Config, baseOpts []rpc.ClientOption) (rpc.Client, io.Closer, error) {
		builds++
		dial := func(name string, opts ...rpc.DialOption) (*grpc.ClientConn, error) {
			dials++
			b := manual.NewBuilderWithScheme("test")
			b.CloseCallback = func() { closed <- name }
			cli, err := rpc.NewClient(append([]rpc.ClientOption{rpc.WithResolverBuilder(b)}, baseOpts...)...)
			require.NoError(t, err)
			conn, err := cli.Conn(name, opts...)
			require.NoError(t, err)
			conn.Connect()
			return conn, nil
		}
		return &stubRPCClient{dial: dial}, closeFunc(func() error {
			closes++
			closed <- "backend"
			return nil
		}), nil
	}

	clients, err := newGRPCClients(cfg, nil, discover)
	require.NoError(t, err)
	require.Zero(t, builds, "discovery backend should be opened lazily")
	require.Nil(t, clients.Conn("passport.AccountService"))

	// Invalid service names must fail fast without opening the discovery backend.
	_, err = clients.Dial("")
	require.ErrorIs(t, err, rpc.ErrInvalidServiceName)
	_, err = clients.Dial("bad/name")
	require.ErrorIs(t, err, rpc.ErrInvalidServiceName)
	require.Zero(t, builds, "invalid Dial must not open etcd backend")

	conn1, err := clients.Dial("passport.AccountService")
	require.NoError(t, err)
	require.NotNil(t, conn1)
	require.Equal(t, conn1, clients.Conn("passport.AccountService"))

	// Second Dial must reuse the cached connection via rpc.Client.
	conn2, err := clients.Dial("passport.AccountService")
	require.NoError(t, err)
	require.Equal(t, conn1, conn2)
	require.Equal(t, 1, builds)
	require.Equal(t, 1, dials)

	require.NoError(t, clients.Close())
	require.Equal(t, 1, closes)
	require.Equal(t, "passport.AccountService", <-closed)
	require.Equal(t, "backend", <-closed)
}

func TestOutboundDialSelfHealsAfterConnShutdown(t *testing.T) {
	cfg := &config.Config{}
	cfg.Etcd.GRPC.Addr = "127.0.0.1:2379"
	cfg.GRPCClient.Targets = map[string]config.GRPCTarget{
		"fixed":     {Mode: "fixed", Address: "127.0.0.1:9000"},
		"discovery": {Mode: "discovery", ServiceName: "passport.AccountService"},
	}

	var dials int
	discover := func(_ *config.Config, baseOpts []rpc.ClientOption) (rpc.Client, io.Closer, error) {
		b := manual.NewBuilderWithScheme("test")
		cli, err := rpc.NewClient(append([]rpc.ClientOption{rpc.WithResolverBuilder(b)}, baseOpts...)...)
		if err != nil {
			return nil, nil, err
		}
		return &stubRPCClient{
			dial: func(name string, opts ...rpc.DialOption) (*grpc.ClientConn, error) {
				dials++
				return cli.Conn(name, opts...)
			},
		}, nil, nil
	}

	clients, err := newGRPCClients(cfg, nil, discover)
	require.NoError(t, err)
	defer func() { require.NoError(t, clients.Close()) }()

	// Fixed connection self-heals after external Close.
	fixed1, err := clients.Dial("fixed")
	require.NoError(t, err)
	require.NoError(t, fixed1.Close())
	require.Equal(t, connectivity.Shutdown, fixed1.GetState())
	fixed2, err := clients.Dial("fixed")
	require.NoError(t, err)
	require.NotSame(t, fixed1, fixed2)
	require.NotEqual(t, connectivity.Shutdown, fixed2.GetState())

	// Discovery connection self-heals after external Close.
	disc1, err := clients.Dial("discovery")
	require.NoError(t, err)
	require.NoError(t, disc1.Close())
	require.Equal(t, connectivity.Shutdown, disc1.GetState())
	disc2, err := clients.Dial("discovery")
	require.NoError(t, err)
	require.NotSame(t, disc1, disc2)
	require.NotEqual(t, connectivity.Shutdown, disc2.GetState())
	require.Equal(t, 2, dials)
}
