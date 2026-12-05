package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/goairix/registry"
	registryetcd "github.com/goairix/registry/backend/etcd"
	"github.com/google/uuid"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/goairix/app/internal/infrastructure/config"
)

const (
	registryTimeout = 5 * time.Second  // Limit a single registry operation during startup.
	registryTTL     = 10 * time.Second // Retain the lease lifetime used by both legacy publishers.
)

// Publications owns the backends and registrations created during one app startup.
// Startup is sequential. Withdraw runs once, after the final in-flight Register returns.
type Publications struct {
	cfg        *config.Config
	http, grpc *registryetcd.Backend
	handles    []registry.Registration
	once       sync.Once
	closeErr   error
}

func endpoints(values []string) []string {
	var result []string
	for _, value := range values {
		for endpoint := range strings.SplitSeq(value, ",") {
			if endpoint = strings.TrimSpace(endpoint); endpoint != "" {
				result = append(result, endpoint)
			}
		}
	}
	return result
}

// NewPublications opens only the backends required by locally enabled endpoints.
func NewPublications(ctx context.Context, cfg *config.Config) (*Publications, error) {
	p := &Publications{cfg: cfg}
	if err := p.open(ctx); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), registryTimeout)
		defer cancel()
		return nil, errors.Join(err, p.Withdraw(cleanup))
	}
	return p, nil
}

func (p *Publications) open(ctx context.Context) error {
	cfg := p.cfg
	if cfg.Gateway.Enabled && cfg.Server.HTTP.Enabled {
		if cfg.Gateway.Type != "etcd" {
			return fmt.Errorf("unsupported gateway type %q", cfg.Gateway.Type)
		}
		settings := cfg.Gateway.Etcd
		ep := endpoints(settings.Endpoints)
		if len(ep) == 0 {
			return errors.New("gateway.etcd.endpoints is empty")
		}
		clientCfg := clientv3.Config{
			Endpoints:   ep,
			Username:    settings.Username,
			Password:    settings.Password,
			DialTimeout: registryTimeout,
		}
		b, err := registryetcd.New(clientCfg, registryTTL)
		if err != nil {
			return err
		}
		p.http = b
	}
	if cfg.PublishGRPC() {
		b, err := grpcBackend(cfg)
		if err != nil {
			return err
		}
		p.grpc = b
	}
	if p.http == nil || p.grpc == nil {
		return nil
	}
	conflict := registryetcd.ValidatePrefixes(cfg.Gateway.Etcd.Prefix, cfg.Etcd.GRPC.KeyPrefix)
	if conflict == nil {
		return nil
	}
	// Endpoint aliases can address the same cluster. Resolve the cluster identity
	// before allowing overlapping namespaces under different credentials or URLs.
	httpID, err := p.http.ClusterID(ctx)
	if err != nil {
		return fmt.Errorf("identify HTTP registry cluster: %w", err)
	}
	grpcID, err := p.grpc.ClusterID(ctx)
	if err != nil {
		return fmt.Errorf("identify gRPC registry cluster: %w", err)
	}
	if httpID == grpcID {
		return conflict
	}
	return nil
}

func (p *Publications) register(
	ctx context.Context,
	b registry.Registrar,
	inst registry.Instance,
	opts ...registry.RegisterOption,
) error {
	op, cancel := context.WithTimeout(ctx, registryTimeout)
	defer cancel()
	inst.ID = uuid.NewString()
	h, err := b.Register(op, inst, opts...)
	if err != nil {
		return fmt.Errorf("register %s %q: %w", inst.Protocol, inst.Name, err)
	}
	p.handles = append(p.handles, h)
	return nil
}

// Withdraw stops every renewal before spending one shared budget on remote cleanup.
func (p *Publications) Withdraw(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.once.Do(func() {
		for _, h := range p.handles {
			h.Stop()
		}
		failures := make([]error, len(p.handles))
		var wg sync.WaitGroup
		for i, h := range p.handles {
			wg.Go(func() { failures[i] = h.Revoke(ctx) })
		}
		wg.Wait()
		for _, b := range []*registryetcd.Backend{p.http, p.grpc} {
			if b != nil {
				failures = append(failures, b.Shutdown(ctx))
			}
		}
		p.closeErr = errors.Join(failures...)
	})
	return p.closeErr
}
