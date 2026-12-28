package provider

import (
	"context"
	"crypto/tls"
	"io"
	"maps"

	"github.com/goairix/registry"
	registryetcd "github.com/goairix/registry/backend/etcd"
	registrygrpc "github.com/goairix/registry/grpc"
	"github.com/goairix/rpc/endpoint"
	"github.com/goairix/rpc/naming"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/resolver"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/server"
)

func grpcBackend(cfg *config.Config) (*registryetcd.Backend, error) {
	settings := cfg.Etcd.GRPC
	c := clientv3.Config{
		Endpoints:   endpoints([]string{settings.Addr}),
		Username:    settings.Username,
		Password:    settings.Password,
		DialTimeout: registryTimeout,
	}
	if settings.TLS {
		c.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return registryetcd.New(c, registryTTL)
}

// NewGRPCDiscovery creates the outbound resolver on explicit request, independently
// of local listeners. Close its backend after closing the caller's ClientConns.
func NewGRPCDiscovery(cfg *config.Config) (resolver.Builder, io.Closer, error) {
	b, err := grpcBackend(cfg)
	if err != nil {
		return nil, nil, err
	}
	return registrygrpc.NewBuilder(b, cfg.Etcd.GRPC.KeyPrefix, endpoint.WithEndpointWeight), b, nil
}

// PublishGRPC publishes one key per logical name bound to the same gRPC socket.
// onChange receives the metadata expected by existing service callbacks.
func (p *Publications) PublishGRPC(
	ctx context.Context,
	bound string,
	services []naming.Instance,
	onChange func(naming.Instance),
) error {
	if p.grpc == nil {
		return nil
	}
	addr, err := server.AdvertiseAddress(bound, p.cfg.Server.GRPC.Host)
	if err != nil {
		return err
	}
	var opts []registry.RegisterOption
	if onChange != nil {
		opts = append(opts, registry.WithOnChange(func(v registry.Instance) {
			onChange(naming.Instance{
				ID:           v.ID,
				ServiceName:  v.Name,
				Address:      v.Address,
				Version:      v.Version,
				Env:          v.Env,
				Weight:       v.Weight,
				Status:       naming.Status(v.Status),
				Tags:         v.Tags,
				Metadata:     v.Properties,
				RegisterTime: v.RegisteredAt.Unix(),
			})
		}))
	}
	for _, m := range services {
		weight := m.Weight
		if weight <= 0 {
			weight = naming.DefaultWeight
		}
		props := maps.Clone(m.Metadata)
		if props == nil {
			props = map[string]string{}
		}
		inst := registry.Instance{
			Scope: registry.Scope{
				Protocol:  registry.GRPC,
				Namespace: p.cfg.Etcd.GRPC.KeyPrefix,
				Name:      m.ServiceName,
			},
			Address:    addr,
			Status:     registry.StatusUp,
			Weight:     weight,
			Version:    m.Version,
			Env:        m.Env,
			Tags:       m.Tags,
			Properties: props,
		}
		if err := p.register(ctx, p.grpc, inst, opts...); err != nil {
			return err
		}
	}
	return nil
}
