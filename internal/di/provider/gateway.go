package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"github.com/goairix/gateway/sdk"
	"github.com/goairix/gateway/sdk/etcd"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/pkg/helper"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

// RegisterGateway publishes the running HTTP listener. Closing the returned registry withdraws it.
func RegisterGateway(ctx context.Context, cfg *config.Config, listenAddr string) (io.Closer, error) {
	if !cfg.Gateway.Enabled || !cfg.Server.HTTP.Enabled {
		return nil, nil
	}
	if cfg.Gateway.Type != "etcd" {
		return nil, fmt.Errorf("unsupported gateway type %q", cfg.Gateway.Type)
	}
	settings := cfg.Gateway.Etcd
	var endpoints []string
	for _, entry := range settings.Endpoints {
		for endpoint := range strings.SplitSeq(entry, ",") {
			endpoint = strings.TrimSpace(endpoint)
			if endpoint != "" {
				endpoints = append(endpoints, endpoint)
			}
		}
	}
	if len(endpoints) == 0 {
		return nil, errors.New("gateway.etcd.endpoints is empty")
	}
	if strings.TrimSpace(cfg.App.Name) == "" || strings.Contains(cfg.App.Name, "/") {
		return nil, errors.New("gateway registration requires a non-empty app.name without '/'")
	}
	addr, err := netip.ParseAddrPort(listenAddr)
	if err != nil {
		return nil, fmt.Errorf("gateway HTTP listener address: %w", err)
	}
	host := addr.Addr().Unmap().String()
	if addr.Addr().IsUnspecified() {
		host, err = helper.OutboundIP()
		if err != nil {
			return nil, fmt.Errorf("gateway HTTP advertise address: %w", err)
		}
	}

	registry, err := etcd.NewRegistry(endpoints,
		etcd.WithPrefix(cmp.Or(settings.Prefix, "/services/")),
		etcd.WithAuth(settings.Username, settings.Password),
	)
	if err != nil {
		return nil, fmt.Errorf("create gateway registry: %w", err)
	}
	instance, err := registry.Register(ctx, sdk.ServiceInstance{
		Name:     cfg.App.Name,
		Host:     host,
		Port:     int(addr.Port()),
		Version:  cmp.Or(cfg.App.Version, cfg.Monitor.ServiceVersion),
		Metadata: map[string]string{"protocol": "http", "env": cfg.App.Environment},
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("register HTTP service %q: %w", cfg.App.Name, err), registry.Close())
	}
	logger.Info(ctx, "HTTP 服务已注册到网关",
		logger.AddField("service", instance.Name), logger.AddField("host", instance.Host), logger.AddField("port", instance.Port))
	return registry, nil
}
