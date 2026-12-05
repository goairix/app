//go:build wireinject

package di

import (
	"context"

	"github.com/google/wire"

	"github.com/goairix/app/internal/infrastructure/config"
)

// initApp 装配已启用入口共用的基础设施和服务。
func initApp(ctx context.Context, cfg *config.Config, entries []entrySpec, owner *lifetime) (*App, error) {
	wire.Build(
		InfrastructureSet,
		ModulesSet,
		ServerSet,
		NewApp,
	)
	return nil, nil
}
