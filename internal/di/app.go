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
	*lifetime
}

// lifetime owns resources from the first acquisition, including during a failed Wire build.
type lifetime struct {
	monitor      *telemetry.Monitor // Flush after business resources and the logger have closed.
	configResult *config.LoadResult
	closers      []func(context.Context) error
	closeOnce    sync.Once
	closeErr     error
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
	owner := &lifetime{configResult: loaded}
	// A constructor may panic. Roll back immediately while preserving that panic for the caller.
	defer func() {
		if result != nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		closeErr := owner.closeOwned(cleanup)
		if owner.monitor != nil {
			closeErr = errors.Join(closeErr, owner.monitor.Shutdown(cleanup))
		}
		closeErr = errors.Join(closeErr, owner.closeConfig())
		if closeErr != nil {
			slog.Error("application startup cleanup", "error", closeErr)
			err = errors.Join(err, closeErr)
		}
	}()
	return initApp(ctx, cfg, entries, owner)
}

// NewApp mounts the selected entries in order, sharing the resources created by Wire.
func NewApp(
	ctx context.Context,
	entries []entrySpec,
	cfg *config.Config,
	owner *lifetime,
	logger *zap.Logger,
	tx transactions.TransactionManager,
	clients redisRoles,
	queue *mq.Client,
	st *storage.Storage,
	outbound *provider.GRPCClients,
	routes *HTTP.HandlerRegistry,
	httpServer *http.Server,
	healthServer *health.Server,
) (*App, error) {
	app := &App{
		Config:          cfg,
		lifetime:        owner,
		Monitor:         owner.monitor,
		Logger:          logger,
		TxManager:       tx,
		RedisMain:       clients.main,
		RedisCache:      clients.cache,
		MessageQueue:    queue,
		Storage:         st,
		GRPCClients:     outbound,
		HandlerRegistry: routes,
		HTTPServer:      httpServer,
		HealthServer:    healthServer,
	}
	for _, entry := range entries {
		if err := entry.mount(ctx, app); err != nil {
			return nil, fmt.Errorf("%s: %w", entry.name, err)
		}
	}
	return app, nil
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
	if app.lifetime == nil || app.configResult == nil {
		return nil
	}
	return app.configResult.Watch(ctx, config.Publish)
}

func (owner *lifetime) own(closeResource func() error) {
	owner.closers = append(owner.closers, func(context.Context) error { return closeResource() })
}

// CloseResources stops configuration updates and releases each acquired resource once, in reverse order.
func (app *App) CloseResources(ctx context.Context) error {
	return errors.Join(app.closeConfig(), app.closeOwned(ctx))
}

func (owner *lifetime) closeConfig() error {
	if owner == nil || owner.configResult == nil {
		return nil
	}
	return owner.configResult.Close()
}

func (owner *lifetime) closeOwned(ctx context.Context) error {
	if owner == nil {
		return nil
	}
	owner.closeOnce.Do(func() {
		for _, closeResource := range slices.Backward(owner.closers) {
			owner.closeErr = errors.Join(owner.closeErr, closeResource(ctx))
		}
	})
	return owner.closeErr
}

// ShutdownMonitor flushes telemetry after business shutdown, within the same deadline.
func (app *App) ShutdownMonitor(ctx context.Context) error {
	if app.Monitor == nil {
		return nil
	}
	return app.Monitor.Shutdown(ctx)
}
