package di

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/mq"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/storage"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry"
	"github.com/goairix/app/internal/infrastructure/server/health"
	"github.com/goairix/app/internal/infrastructure/server/http"
	HTTP "github.com/goairix/app/internal/interfaces/http"
)

// Validate selected modules before starting telemetry or opening the application log.
func provideLogger(ctx context.Context, cfg *config.Config, _ requirements, owner *lifetime) (*zap.Logger, error) {
	if cfg.Monitor.IsEnabled() {
		monitor, err := telemetry.InitMonitor(ctx, cfg)
		if err != nil {
			return nil, fmt.Errorf("monitor: %w", err)
		}
		owner.monitor = monitor
	}
	log, closeLog, err := provider.ProvideLogger(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("log: %w", err)
	}
	owner.own(closeLog)
	return log, nil
}

func provideDatabase(
	ctx context.Context,
	cfg *config.Config,
	req requirements,
	owner *lifetime,
) (transactions.TransactionManager, error) {
	if !req.database {
		return nil, nil
	}
	tx, closePool, err := provider.ProvideDB(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	owner.own(closePool)
	return tx, nil
}

// redisRoles keeps the main and cache pools distinct even though their Go types match.
type redisRoles struct{ main, cache redis.Client }

func provideRedis(
	ctx context.Context,
	cfg *config.Config,
	req requirements,
	owner *lifetime,
) (clients redisRoles, err error) {
	if req.cacheRedis {
		clients.cache, err = redis.Open(ctx, cfg.Redis.Cache)
		if err != nil {
			return clients, fmt.Errorf("redis.cache: %w", err)
		}
		owner.own(clients.cache.Close)
	}
	if req.mainRedis {
		clients.main, err = redis.Open(ctx, cfg.Redis.Main)
		if err != nil {
			return clients, fmt.Errorf("redis.main: %w", err)
		}
		owner.own(clients.main.Close)
	}
	return clients, nil
}

// provideProfileCache supplies the cache for the SQL-backed user repository and tracks its cleanup.
func provideProfileCache(
	cfg *config.Config,
	tx transactions.TransactionManager,
	client redis.Client,
	owner *lifetime,
) contracts.Cache {
	if tx == nil {
		return nil
	}
	if cfg.Cache.Driver == "redis" {
		if client == nil {
			return nil
		}
		return driver.NewRedisWithClient(client, cfg.Redis.Cache.KeyPrefix)
	}
	memory := driver.NewMemoryCache()
	owner.own(memory.Close)
	return memory
}

func provideQueue(ctx context.Context, cfg *config.Config, req requirements, owner *lifetime) (*mq.Client, error) {
	if !req.queue {
		return nil, nil
	}
	queue, err := provider.ProvideMessageQueue(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("message_queue: %w", err)
	}
	owner.closers = append(owner.closers, queue.Close)
	return queue, nil
}

func provideStorage(
	cfg *config.Config,
	req requirements,
	clients redisRoles,
	owner *lifetime,
) (*storage.Storage, error) {
	if !req.storage {
		return nil, nil
	}
	st, err := storage.Open(cfg, clients.main)
	if err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	owner.own(st.Close)
	return st, nil
}

func provideGRPCClients(cfg *config.Config, req requirements, owner *lifetime) (*provider.GRPCClients, error) {
	hasDiscovery := strings.Trim(cfg.Etcd.GRPC.Addr, " ,\t\r\n") != ""
	if len(req.targets) == 0 && !hasDiscovery && len(cfg.GRPCClient.Targets) == 0 {
		return nil, nil
	}
	clients, err := provider.NewGRPCClients(cfg, req.targets)
	if err != nil {
		return nil, err
	}
	owner.own(clients.Close)
	return clients, nil
}

func provideHTTPServer(
	cfg *config.Config,
	routes *HTTP.HandlerRegistry,
	st *storage.Storage,
) *http.Server {
	if !cfg.Server.HTTP.Enabled {
		return nil
	}
	return http.NewServer(cfg, routes, st)
}

func provideHealthServer(cfg *config.Config) *health.Server {
	if !cfg.Server.Health.Enabled {
		return nil
	}
	return health.NewServer(cfg)
}
