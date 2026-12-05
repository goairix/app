//go:build wireinject

package di

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/google/wire"

	"github.com/goairix/app/internal/infrastructure/config"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
	"github.com/goairix/app/internal/infrastructure/server/grpc"
	"github.com/goairix/app/internal/infrastructure/server/websocket"
	"github.com/goairix/app/internal/interfaces/http/router"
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

// 以下 injector 只在对应入口启用时调用，复用 initApp 已打开的资源。
func wirePassport(app *App) func(*gin.Engine) {
	panic(wire.Build(EntrySet, router.Passport))
}

func wireUpload(app *App) func(*gin.Engine) {
	panic(wire.Build(EntrySet, router.Upload))
}

func wireFileGRPC(app *App) *grpc.Server {
	panic(wire.Build(EntrySet))
}

func wireWebSocket(app *App) *websocket.Server {
	panic(wire.Build(EntrySet))
}

func wireEvents(app *App) *eventServer.Server {
	panic(wire.Build(EntrySet))
}
