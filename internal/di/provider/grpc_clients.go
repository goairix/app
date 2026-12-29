package provider

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/goairix/rpc"
	"github.com/goairix/rpc/naming"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/keepalive"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// GRPCClients manages outbound gRPC connections with lazy service-registry discovery
// backed by rpc.Client and optional explicit grpc_client.targets overrides.
type GRPCClients struct {
	cfg           *config.Config
	clientOpts    []rpc.ClientOption
	openDiscovery func(*config.Config, []rpc.ClientOption) (rpc.Client, io.Closer, error)

	mu              sync.Mutex
	conns           map[string]*grpc.ClientConn // key -> conn (both fixed and discovery aliases)
	fixedClient     rpc.Client                  // fixed-mode conns owned by rpc.Client
	discoveryClient rpc.Client                  // discovery-mode conns cached and owned by rpc.Client
	backend         io.Closer
	closed          bool
	once            sync.Once
	closeErr        error
}

// Conn returns an already-opened connection for name, or nil if name has not been opened yet.
func (c *GRPCClients) Conn(name string) *grpc.ClientConn {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conns[name]
}

// Dial returns a cached *grpc.ClientConn for name or opens one lazily:
//  1. If grpc_client.targets.<name> is configured, honors its explicit fixed or discovery settings.
//  2. Otherwise, if etcd.grpc.addr is configured, discovers <name> directly via the service registry
//     and caches the connection in rpc.Client.
//  3. Otherwise returns an error without having blocked application startup.
func (c *GRPCClients) Dial(name string) (*grpc.ClientConn, error) {
	if c == nil {
		return nil, errors.New("grpc clients are not initialized")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dialLocked(name)
}

func (c *GRPCClients) dialLocked(name string) (*grpc.ClientConn, error) {
	if c.closed {
		return nil, rpc.ErrClientClosed
	}
	if conn, ok := c.conns[name]; ok && conn.GetState() != connectivity.Shutdown {
		return conn, nil
	}

	if _, configured := c.cfg.GRPCClient.Targets[name]; configured {
		if err := c.cfg.ValidateGRPCTarget(name); err != nil {
			return nil, err
		}
		target := c.cfg.GRPCClient.Targets[name]
		switch target.Mode {
		case "fixed":
			conn, err := c.fixedClient.DialAddress(target.Address, rpc.WithDialGRPCOptions(grpc.WithNoProxy()))
			if err != nil {
				return nil, fmt.Errorf("open grpc_client.targets.%s: %w", name, err)
			}
			c.conns[name] = conn
			return conn, nil
		case "discovery":
			conn, err := c.dialDiscoveryLocked(target.ServiceName)
			if err != nil {
				return nil, fmt.Errorf("open grpc_client.targets.%s: %w", name, err)
			}
			c.conns[name] = conn
			return conn, nil
		}
	}

	// Zero-config fallback: when etcd service discovery is configured, dial name directly as the registry service name.
	if strings.Trim(c.cfg.Etcd.GRPC.Addr, " ,\t\r\n") != "" {
		conn, err := c.dialDiscoveryLocked(name)
		if err != nil {
			return nil, fmt.Errorf("discover grpc service %q: %w", name, err)
		}
		c.conns[name] = conn
		return conn, nil
	}

	return nil, fmt.Errorf("grpc_client.targets.%s is not configured and etcd.grpc.addr is empty", name)
}

func (c *GRPCClients) dialDiscoveryLocked(serviceName string) (*grpc.ClientConn, error) {
	if err := naming.ValidateServiceName(serviceName); err != nil {
		return nil, err
	}
	if c.discoveryClient == nil {
		client, backend, err := c.openDiscovery(c.cfg, c.clientOpts)
		if err != nil {
			return nil, err
		}
		c.discoveryClient = client
		c.backend = backend
	}
	return c.discoveryClient.Conn(serviceName)
}

// Close shuts down every fixed ClientConn, the discovery rpc.Client, and their shared backend, once.
func (c *GRPCClients) Close() error {
	if c == nil {
		return nil
	}
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		fixedClient := c.fixedClient
		discoveryClient := c.discoveryClient
		backend := c.backend
		c.fixedClient = nil
		c.conns = nil
		c.discoveryClient = nil
		c.backend = nil
		c.mu.Unlock()

		var errs []error
		if fixedClient != nil {
			if err := fixedClient.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if discoveryClient != nil {
			if err := discoveryClient.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if backend != nil {
			errs = append(errs, backend.Close())
		}
		c.closeErr = errors.Join(errs...)
	})
	return c.closeErr
}

// NewGRPCClients prepares outbound gRPC clients and eagerly opens any declared startup names.
// When names is empty, the returned handle still supports lazy discovery via Dial.
func NewGRPCClients(cfg *config.Config, names []string) (*GRPCClients, error) {
	return newGRPCClients(
		cfg,
		names,
		func(cfg *config.Config, opts []rpc.ClientOption) (rpc.Client, io.Closer, error) {
			builder, backend, err := NewGRPCDiscovery(cfg)
			if err != nil {
				return nil, nil, err
			}
			clientOpts := append([]rpc.ClientOption{rpc.WithResolverBuilder(builder)}, opts...)
			cli, err := rpc.NewClient(clientOpts...)
			if err != nil {
				return nil, nil, errors.Join(err, backend.Close())
			}
			return cli, backend, nil
		},
	)
}

func newGRPCClients(
	cfg *config.Config,
	names []string,
	openDiscovery func(*config.Config, []rpc.ClientOption) (rpc.Client, io.Closer, error),
) (result *GRPCClients, err error) {
	tracingOptions := []otelgrpc.Option{
		otelgrpc.WithTracerProvider(trace.PropagationProvider()),
		otelgrpc.WithMeterProvider(noop.NewMeterProvider()),
		otelgrpc.WithPropagators(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		)),
	}
	if cfg.Monitor.IsEnabled() {
		tracingOptions = nil // Use the providers installed at startup.
	}
	tracing := grpc.WithStatsHandler(otelgrpc.NewClientHandler(tracingOptions...))
	clientKeepalive := grpc.WithKeepaliveParams(keepalive.ClientParameters{
		Time:                60 * time.Second,
		Timeout:             20 * time.Second,
		PermitWithoutStream: true,
	})
	clientOpts := []rpc.ClientOption{
		rpc.WithInsecure(),
		rpc.WithLB(rpc.RoundRobin),
		rpc.WithGRPCDialOptions(tracing, clientKeepalive),
	}
	fixedClient, err := rpc.NewClient(clientOpts...)
	if err != nil {
		return nil, err
	}
	clients := &GRPCClients{
		cfg:           cfg,
		clientOpts:    clientOpts,
		openDiscovery: openDiscovery,
		conns:         make(map[string]*grpc.ClientConn, len(names)),
		fixedClient:   fixedClient,
	}
	// Until the completed handle is returned, this constructor owns rollback on errors and panics.
	defer func() {
		if result == nil {
			err = errors.Join(err, clients.Close())
		}
	}()
	for _, name := range names {
		if _, err := clients.Dial(name); err != nil {
			return nil, err
		}
	}
	return clients, nil
}
