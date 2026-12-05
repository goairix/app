package di

import (
	"context"

	"github.com/gin-gonic/gin"
	passport "github.com/goairix/app/internal/application/passport/service"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/migration"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/wx"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
)

// runMigration completes schema and seed work before any listener or consumer can start.
func runMigration(ctx context.Context, a *App) error {
	if err := migration.Migrate(ctx, a.TxManager); err != nil {
		return err
	}
	return migration.Seed(ctx, a.TxManager)
}

// provideProfileCache owns the memory cache worker and borrows the shared Redis pool.
func provideProfileCache(cfg *config.Config, client redis.Client, owner *lifetime) contracts.Cache {
	if cfg.Cache.Driver == "redis" {
		return driver.NewRedisWithClient(client, cfg.Redis.Cache.KeyPrefix)
	}
	memory := driver.NewMemoryCache()
	owner.own(memory.Close)
	return memory
}

func provideWeChatLogin(cfg *config.Config, client redis.Client) passport.WeChatLogin {
	return wx.NewLogin(client, cfg.Redis.Cache.KeyPrefix)
}

func mountPassport(_ context.Context, a *App) error {
	a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, wirePassport(a))
	return nil
}

func mountUpload(_ context.Context, a *App) error {
	a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, wireUpload(a))
	return nil
}

func mountStatic(_ context.Context, a *App) error {
	a.HandlerRegistry.Routes = append(a.HandlerRegistry.Routes, func(engine *gin.Engine) { engine.Static("/uploads", "./uploads") })
	return nil
}

func mountFileGRPC(_ context.Context, a *App) error {
	a.GRPCServer = wireFileGRPC(a)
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
	a.WSServer = wireWebSocket(a)
	return nil
}

// eventEntry exposes the same consumer used by the event server.
type eventEntry struct {
	consumer *event.ConsumerService
	server   *eventServer.Server
}

func mountConsumer(_ context.Context, a *App) error {
	entry := wireEvents(a)
	a.EventConsumer, a.EventServer = entry.consumer, entry.server
	return nil
}
