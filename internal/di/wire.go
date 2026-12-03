//go:build wireinject
// +build wireinject

package di

import (
	"context"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/google/wire"
)

// initApp wires providers after the initial configuration has been loaded.
func initApp(ctx context.Context, loadResult *config.LoadResult) (*App, error) {
	panic(wire.Build(
		InfrastructureSet, // 基础设施
		ModulesSet,        // 业务模块
		ServerSet,         // 服务模块
		NewApp,
	))
	return nil, nil
}
