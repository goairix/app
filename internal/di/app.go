package di

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/event"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/cache"
	"github.com/goairix/app/internal/infrastructure/pkg/mq"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry"
	"github.com/goairix/app/internal/infrastructure/server"
	eventServer "github.com/goairix/app/internal/infrastructure/server/event"
	"github.com/goairix/app/internal/infrastructure/server/grpc"
	"github.com/goairix/app/internal/infrastructure/server/health"
	"github.com/goairix/app/internal/infrastructure/server/http"
	"github.com/goairix/app/internal/infrastructure/server/websocket"
	HTTP "github.com/goairix/app/internal/interfaces/http"
	"go.uber.org/zap"
)

// App owns the startup snapshot, selected resource handles and enabled listeners.
type App struct {
	Config                *config.Config
	Logger                *zap.Logger
	Monitor               *telemetry.Monitor
	TxManager             transactions.TransactionManager
	RedisMain, RedisCache redis.Client
	MessageQueue          *mq.Client
	Storage               *storage.Storage
	GRPCClients           *provider.GRPCClients
	HandlerRegistry       *HTTP.HandlerRegistry
	HTTPServer            *http.Server
	GRPCServer            *grpc.Server
	WSServer              *websocket.Server
	HealthServer          *health.Server
	EventServer           *eventServer.Server
	EventConsumer         *event.ConsumerService
	speechTokens          cache.Cache
	configResult          *config.LoadResult
	closers               []func(context.Context) error
	closeOnce             sync.Once
	closeErr              error
}

// InitApp loads the configuration before validating entries and opening their shared resources.
func InitApp(ctx context.Context) (*App, error) {
	loaded, err := provider.ProvideConfig()
	if err != nil {
		return nil, err
	}
	return assemble(ctx, loaded.Config, serviceEntries(loaded.Config), loaded)
}

func assemble(ctx context.Context, cfg *config.Config, entries []entrySpec, loaded *config.LoadResult) (result *App, err error) {
	app := &App{Config: cfg, configResult: loaded}
	// A constructor may panic. Roll back immediately while preserving that panic for the caller.
	defer func() {
		if result != nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		closeErr := errors.Join(app.closeOwned(cleanup), app.ShutdownMonitor(cleanup), app.closeConfig())
		if closeErr != nil {
			slog.Error("application startup cleanup", "error", closeErr)
			err = errors.Join(err, closeErr)
		}
	}()
	req, err := resolveComponents(cfg, entries)
	if err != nil {
		panic(err)
	}
	if err = app.openResources(ctx, req); err != nil {
		return nil, err
	}
	if cfg.Server.HTTP.Enabled {
		app.HandlerRegistry = &HTTP.HandlerRegistry{}
	}
	for _, entry := range entries {
		if err = entry.mount(ctx, app); err != nil {
			return nil, fmt.Errorf("%s: %w", entry.name, err)
		}
	}
	if app.HandlerRegistry != nil {
		app.HTTPServer = http.NewServer(cfg, app.HandlerRegistry)
	}
	if cfg.Server.Health.Enabled {
		app.HealthServer = health.NewServer(cfg)
	}
	return app, nil
}

func (app *App) openResources(ctx context.Context, req requirements) error {
	cfg := app.Config
	var err error
	if cfg.Monitor.IsEnabled() {
		app.Monitor, err = telemetry.InitMonitor(ctx, cfg)
		if err != nil {
			return fmt.Errorf("monitor: %w", err)
		}
	}
	var closeLog func() error
	app.Logger, closeLog, err = provider.ProvideLogger(ctx, cfg)
	if err != nil {
		return fmt.Errorf("log: %w", err)
	}
	app.own(closeLog)
	if req.resources[componentSQL] {
		var closePool func() error
		app.TxManager, closePool, err = provider.ProvideDB(ctx, cfg)
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		app.own(closePool)
	}
	if req.resources[componentCache] {
		app.RedisCache, err = redis.Open(ctx, cfg.Redis.Cache)
		if err != nil {
			return fmt.Errorf("redis.cache: %w", err)
		}
		app.own(app.RedisCache.Close)
	}
	if req.resources[componentMain] {
		app.RedisMain, err = redis.Open(ctx, cfg.Redis.Main)
		if err != nil {
			return fmt.Errorf("redis.main: %w", err)
		}
		app.own(app.RedisMain.Close)
	}
	if req.resources[componentMQ] {
		app.MessageQueue, err = provider.ProvideMessageQueue(cfg)
		if err != nil {
			return fmt.Errorf("message_queue: %w", err)
		}
		app.closers = append(app.closers, app.MessageQueue.Close)
	}
	if req.resources[componentStorage] {
		app.Storage, err = storage.Open(cfg, app.RedisMain)
		if err != nil {
			return fmt.Errorf("storage: %w", err)
		}
	}
	if len(req.targets) > 0 {
		app.GRPCClients, err = provider.NewGRPCClients(cfg, req.targets)
		if err != nil {
			return err
		}
		app.own(app.GRPCClients.Close)
	}
	return nil
}

// Servers returns the start order, omitting disabled listeners and consumers.
func (app *App) Servers() []server.Server {
	var result []server.Server
	if app.EventServer != nil {
		result = append(result, app.EventServer)
	}
	if app.GRPCServer != nil {
		result = append(result, app.GRPCServer)
	}
	if app.HTTPServer != nil {
		result = append(result, app.HTTPServer)
	}
	if app.WSServer != nil {
		result = append(result, app.WSServer)
	}
	if app.HealthServer != nil {
		result = append(result, app.HealthServer)
	}
	return result
}

// StartConfigWatcher publishes new business settings. Resource ownership stays with the startup snapshot.
func (app *App) StartConfigWatcher(ctx context.Context) error {
	if app.configResult == nil {
		return nil
	}
	return app.configResult.Watch(ctx, config.Publish)
}

func (app *App) own(closeResource func() error) {
	app.closers = append(app.closers, func(context.Context) error { return closeResource() })
}

// CloseResources stops configuration updates and releases each acquired resource once, in reverse order.
func (app *App) CloseResources(ctx context.Context) error {
	return errors.Join(app.closeConfig(), app.closeOwned(ctx))
}

func (app *App) closeConfig() error {
	if app.configResult == nil {
		return nil
	}
	return app.configResult.Close()
}

func (app *App) closeOwned(ctx context.Context) error {
	app.closeOnce.Do(func() {
		for _, closeResource := range slices.Backward(app.closers) {
			app.closeErr = errors.Join(app.closeErr, closeResource(ctx))
		}
	})
	return app.closeErr
}

// ShutdownMonitor flushes telemetry after business shutdown, within the same deadline.
func (app *App) ShutdownMonitor(ctx context.Context) error {
	if app.Monitor == nil {
		return nil
	}
	return app.Monitor.Shutdown(ctx)
}
