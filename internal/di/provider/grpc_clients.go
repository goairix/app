package provider

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/goairix/rpc"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// GRPCClients manages outbound gRPC connections with lazy service-registry discovery
// backed by rpc.ClientPool and optional explicit grpc_client.targets overrides.
type GRPCClients struct {
	cfg           *config.Config
	fixedOptions  []grpc.DialOption
	discoveryOpts []rpc.ServiceDiscoveryOption
	openDiscovery func(*config.Config) (rpc.ServiceDiscovery, io.Closer, error)

	mu       sync.Mutex
	conns    map[string]*grpc.ClientConn // key -> conn (both fixed and discovery aliases)
	fixed    map[string]*grpc.ClientConn // fixed-mode conns owned directly by GRPCClients
	pool     rpc.ClientPool              // discovery-mode conns cached and owned by rpc.ClientPool
	backend  io.Closer
	closed   bool
	once     sync.Once
	closeErr error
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
//     and caches the connection in rpc.ClientPool.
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
		return nil, rpc.ErrClientPoolClosed
	}
	if conn, ok := c.conns[name]; ok {
		return conn, nil
	}

	if _, configured := c.cfg.GRPCClient.Targets[name]; configured {
		if err := c.cfg.ValidateGRPCTarget(name); err != nil {
			return nil, err
		}
		target := c.cfg.GRPCClient.Targets[name]
		switch target.Mode {
		case "fixed":
			endpoint := url.URL{
				Scheme: "passthrough",
				Path:   "/" + target.Address,
			}
			conn, err := grpc.NewClient(endpoint.String(), c.fixedOptions...)
			if err != nil {
				return nil, fmt.Errorf("open grpc_client.targets.%s: %w", name, err)
			}
			c.fixed[name] = conn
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
	if strings.TrimSpace(serviceName) == "" ||
		serviceName != strings.TrimSpace(serviceName) ||
		strings.ContainsAny(serviceName, "/ \t\r\n") ||
		serviceName == "." || serviceName == ".." {
		return nil, fmt.Errorf("%w: %q", rpc.ErrInvalidServiceName, serviceName)
	}
	if c.pool == nil {
		discovery, backend, err := c.openDiscovery(c.cfg)
		if err != nil {
			return nil, err
		}
		c.backend = backend
		c.pool = rpc.NewClientPool(discovery, c.discoveryOpts...)
	}
	return c.pool.Get(serviceName)
}

// Close shuts down every fixed ClientConn, the discovery ClientPool, and their shared backend, once.
func (c *GRPCClients) Close() error {
	if c == nil {
		return nil
	}
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		fixed := c.fixed
		pool := c.pool
		backend := c.backend
		c.fixed = nil
		c.conns = nil
		c.pool = nil
		c.backend = nil
		c.mu.Unlock()

		var errs []error
		for name, conn := range fixed {
			if err := conn.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close grpc_client.targets.%s: %w", name, err))
			}
		}
		if pool != nil {
			if err := pool.Close(); err != nil {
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
	return newGRPCClients(cfg, names, func(cfg *config.Config) (rpc.ServiceDiscovery, io.Closer, error) {
		builder, backend, err := NewGRPCDiscovery(cfg)
		if err != nil {
			return nil, nil, err
		}
		return rpc.NewServiceDiscovery(builder), backend, nil
	})
}

func newGRPCClients(
	cfg *config.Config,
	names []string,
	openDiscovery func(*config.Config) (rpc.ServiceDiscovery, io.Closer, error),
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
	clients := &GRPCClients{
		cfg: cfg,
		fixedOptions: []grpc.DialOption{
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithNoProxy(),
			tracing,
			clientKeepalive,
		},
		discoveryOpts: []rpc.ServiceDiscoveryOption{
			rpc.WithServiceDiscoveryLB(rpc.RoundRobin),
			rpc.WithServiceDiscoveryGrpcDialOption(tracing, clientKeepalive),
		},
		openDiscovery: openDiscovery,
		conns:         make(map[string]*grpc.ClientConn, len(names)),
		fixed:         make(map[string]*grpc.ClientConn),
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
