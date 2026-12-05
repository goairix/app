//go:build wireinject

package di

import (
	"context"

	"github.com/google/wire"

	"github.com/goairix/app/internal/infrastructure/config"
)

// initApp 装配业务模块、基础设施和已启用的协议服务。
func initApp(
	ctx context.Context,
	cfg *config.Config,
	targets []string,
	owner *lifetime,
) (*App, error) {
	wire.Build(
		InfrastructureSet,
		ModulesSet,
		ServerSet,
		NewApp,
	)
	return nil, nil
}
