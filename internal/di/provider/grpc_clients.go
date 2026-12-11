package provider

import (
	"errors"
	"fmt"
	"io"
	"net/url"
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

// GRPCClients owns the selected connections and their shared resolver backend.
type GRPCClients struct {
	conns    map[string]*grpc.ClientConn
	backend  io.Closer
	once     sync.Once
	closeErr error
}

// Conn returns the startup connection for a declared target, or nil for an undeclared target.
func (c *GRPCClients) Conn(name string) *grpc.ClientConn { return c.conns[name] }

// Close shuts down each ClientConn and its resolver before their shared backend, once.
func (c *GRPCClients) Close() error {
	c.once.Do(func() {
		var errs []error
		for name, conn := range c.conns {
			if err := conn.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close grpc_client.targets.%s: %w", name, err))
			}
		}
		if c.backend != nil {
			errs = append(errs, c.backend.Close())
		}
		c.closeErr = errors.Join(errs...)
	})
	return c.closeErr
}

// NewGRPCClients opens only declared downstreams. The caller owns the result after success.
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
	clients := &GRPCClients{conns: make(map[string]*grpc.ClientConn, len(names))}
	// Until the completed handle is returned, this constructor owns rollback on errors and panics.
	defer func() {
		if result == nil {
			err = errors.Join(err, clients.Close())
		}
	}()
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
	fixedOptions := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithNoProxy(),
		tracing,
		clientKeepalive,
	}
	discoveryOptions := []rpc.ServiceDiscoveryOption{
		rpc.WithServiceDiscoveryLB(rpc.RoundRobin),
		rpc.WithServiceDiscoveryGrpcDialOption(tracing, clientKeepalive),
	}
	var discovery rpc.ServiceDiscovery
	for _, name := range names {
		if clients.Conn(name) != nil {
			continue
		}
		if err := cfg.ValidateGRPCTarget(name); err != nil {
			return nil, err
		}
		target := cfg.GRPCClient.Targets[name]
		var conn *grpc.ClientConn
		var err error
		switch target.Mode {
		case "fixed":
			endpoint := url.URL{
				Scheme: "passthrough",
				Path:   "/" + target.Address,
			}
			conn, err = grpc.NewClient(endpoint.String(), fixedOptions...)
		case "discovery":
			if discovery == nil {
				discovery, clients.backend, err = openDiscovery(cfg)
			}
			if err == nil {
				conn, err = discovery.ServiceConn(target.ServiceName, discoveryOptions...)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("open grpc_client.targets.%s: %w", name, err)
		}
		clients.conns[name] = conn
	}
	return clients, nil
}
