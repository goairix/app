package provider

import (
	"cmp"
	"context"

	"github.com/goairix/registry"

	"github.com/goairix/app/internal/infrastructure/pkg/lifecycle"
	"github.com/goairix/app/internal/infrastructure/server"
)

// PublishHTTP publishes the HTTP listener under the name used by gateway routes.
func (p *Publications) PublishHTTP(ctx context.Context, bound string) error {
	if p.http == nil {
		return nil
	}
	addr, err := server.AdvertiseAddress(bound, p.cfg.Server.HTTP.Host)
	if err != nil {
		return err
	}
	cfg := p.cfg
	inst := registry.Instance{
		Scope: registry.Scope{
			Protocol:  registry.HTTP,
			Namespace: cfg.Gateway.Etcd.Prefix,
			Name:      cfg.App.Name,
		},
		Address:  addr,
		Status:   registry.StatusUp,
		Weight:   1,
		Version:  lifecycle.ResolveServiceVersion(cmp.Or(cfg.App.Version, cfg.Monitor.ServiceVersion)),
		Metadata: map[string]string{"protocol": "http", "env": cfg.App.Environment},
	}
	return p.register(ctx, p.http, inst)
}
