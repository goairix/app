package di

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/goairix/app/internal/application/file/event/handler"
	passport "github.com/goairix/app/internal/application/passport/service"
	diEvent "github.com/goairix/app/internal/di/event"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/migration"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
	"github.com/goairix/app/internal/infrastructure/persistence/repository/permission"
	"github.com/goairix/app/internal/infrastructure/persistence/repository/user"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
	"github.com/goairix/app/internal/infrastructure/pkg/wx"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
	"github.com/goairix/app/internal/infrastructure/server/grpc"
	"github.com/goairix/app/internal/infrastructure/server/websocket"
	"github.com/goairix/app/internal/interfaces/http/router"
	ws "github.com/goairix/app/internal/interfaces/websocket"
)

// runMigration completes schema and seed work before any listener or consumer can start.
func runMigration(ctx context.Context, a *App) error {
	if err := migration.Migrate(ctx, a.TxManager); err != nil {
		return err
	}
	return migration.Seed(ctx, a.TxManager)
}

// mountPassport shares the cache connection with WeChat even when user profiles use memory.
func mountPassport(_ context.Context, a *App) error {
	prefix := a.Config.Redis.Cache.KeyPrefix
	var profiles contracts.Cache
	if a.Config.Cache.Driver == "redis" {
		profiles = driver.NewRedisWithClient(a.RedisCache, prefix)
	} else {
		memory := driver.NewMemoryCache()
		a.own(memory.Close)
		profiles = memory
	}
	h := wirePassport(a.TxManager, a.Storage, profiles, wx.NewLogin(a.RedisCache, prefix))
	a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, router.Passport(h))
	return nil
}

func mountUpload(_ context.Context, a *App) error {
	h := wireUpload(a.Config, a.TxManager, a.Storage, provider.ProvideEventBus(a.MessageQueue))
	a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, router.Upload(h))
	return nil
}

func mountStatic(_ context.Context, a *App) error {
	a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, func(engine *gin.Engine) { engine.Static("/uploads", "./uploads") })
	return nil
}

func mountFileGRPC(_ context.Context, a *App) error {
	a.GRPCServer = grpc.NewServer(a.Config, wireFileGRPC(a.TxManager, a.Storage))
	return nil
}

// mountSpeech keeps a single token cache for all sessions until the server stops.
func mountSpeech(_ context.Context, a *App) error {
	if a.Config.Cache.Driver == "redis" {
		a.speechTokens = cache.NewRedisWithClient(a.RedisCache, "")
	} else {
		a.speechTokens = cache.NewMemoryCache()
	}
	return nil
}

func mountWebSocket(_ context.Context, a *App) error {
	verify := passport.NewTokenVerifier(user.NewAccountStatusReader(a.TxManager), permission.NewAdminRepository(a.TxManager))
	a.WSServer = websocket.NewServer(a.Config, ws.NewWebSocket(verify), a.speechTokens)
	return nil
}

func mountConsumer(_ context.Context, a *App) error {
	a.EventConsumer = event.NewEventConsumerService(a.MessageQueue, a.Logger)
	a.EventServer = eventServer.NewEventServer(a.Config, a.EventConsumer, diEvent.NewHandlerRegistry(handler.NewFileUploadedHandler()))
	return nil
}
