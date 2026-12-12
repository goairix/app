package di

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	fileSvc "github.com/goairix/app/internal/application/file/service"
	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/migration"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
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
	*lifetime
}

// lifetime owns resources from the first acquisition, including during a failed Wire build.
type lifetime struct {
	monitor      *telemetry.Monitor // Flush after business resources and the logger have closed.
	configResult *config.LoadResult // 持有配置源，启动回滚或应用关闭时释放。
	closers      []func(context.Context) error
	closeOnce    sync.Once
	closeErr     error
}

// InitApp 加载启动配置，由 Wire 装配业务模块并创建已启用的服务。
func InitApp(ctx context.Context) (*App, error) {
	return InitAppWithTargets(ctx, nil)
}

// InitAppWithTargets opens the named downstreams required by this application's business modules.
func InitAppWithTargets(ctx context.Context, targets []string) (*App, error) {
	owner := &lifetime{}
	return owner.build(ctx, func() (*App, error) {
		var err error
		owner.configResult, err = provider.ProvideConfig()
		if err != nil {
			return nil, err
		}
		return initApp(ctx, owner.configResult.Config, targets, owner)
	})
}

// build transfers acquired resources to App on success and unwinds partial startup on error or panic.
func (owner *lifetime) build(ctx context.Context, build func() (*App, error)) (result *App, err error) {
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
	return build()
}

// NewApp holds the shared resources and enabled servers constructed by Wire.
func NewApp(
	ctx context.Context,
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
	grpcServer *grpc.Server,
	wsServer *websocket.Server,
	consumer *eventServer.Server,
	uploads fileSvc.UploaderApplicationService,
) (*App, error) {
	// Apply schema changes only after all configured resources have opened successfully.
	if cfg.Database.Migration.Enabled {
		if err := migration.Migrate(ctx, tx); err != nil {
			return nil, fmt.Errorf("%s: %w", migrationSetting, err)
		}
		if err := migration.Seed(ctx, tx); err != nil {
			return nil, fmt.Errorf("%s: %w", migrationSetting, err)
		}
	}
	if cfg.Server.HTTP.Enabled {
		owner.startMultipartCleanup(ctx, uploads, logger)
	}
	return &App{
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
		GRPCServer:      grpcServer,
		WSServer:        wsServer,
		EventServer:     consumer,
	}, nil
}

// startMultipartCleanup stops and joins the sweep before closing its database and storage clients.
func (owner *lifetime) startMultipartCleanup(
	ctx context.Context,
	uploads fileSvc.UploaderApplicationService,
	logger *zap.Logger,
) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	owner.closers = append(owner.closers, func(shutdown context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-shutdown.Done():
			return shutdown.Err()
		}
	})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			if err := uploads.CleanupExpiredMultipartUploads(ctx); err != nil && ctx.Err() == nil {
				logger.Warn("清理过期分片上传失败", zap.Error(err))
			}
			if ctx.Err() == nil {
				if err := uploads.CleanupExpiredDirectUploads(ctx); err != nil && ctx.Err() == nil {
					logger.Warn("清理过期客户端直传失败", zap.Error(err))
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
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
	return app.configResult.WatchApplied(ctx, app.applyConfig)
}

// applyConfig publishes the request-time snapshot and reports resources still using the startup snapshot.
func (app *App) applyConfig(next *config.Config) ([]string, error) {
	config.Publish(next)
	var pending []string
	pendingConfigFields(reflect.ValueOf(*app.Config), reflect.ValueOf(*next), "", &pending)
	return pending, nil
}

func pendingConfigFields(startup, next reflect.Value, prefix string, pending *[]string) {
	for i := range startup.NumField() {
		old, updated := startup.Field(i), next.Field(i)
		if reflect.DeepEqual(old.Interface(), updated.Interface()) {
			continue
		}
		name, _, _ := strings.Cut(startup.Type().Field(i).Tag.Get("mapstructure"), ",")
		path := prefix + name
		switch path {
		case "security.jwt.secret", "redis.main.key_prefix",
			"third_party.wx.mini_program.app_id", "third_party.wx.mini_program.secret":
			// Request-time consumers read these exclusively through config.Current().
			continue
		}
		if path == "file" || strings.HasPrefix(path, "file.") {
			// PolicyAdapter reads file policy and direct upload TTL via config.Current().
			continue
		}
		if old.Kind() == reflect.Struct {
			pendingConfigFields(old, updated, path+".", pending)
		} else {
			*pending = append(*pending, path)
		}
	}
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
