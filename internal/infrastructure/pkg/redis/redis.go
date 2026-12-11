package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/goairix/app/internal/infrastructure/config"
)

// Client redis客户端
type Client interface {
	redis.UniversalClient
	Close() error
	Ping(ctx context.Context) *redis.StatusCmd
}

var (
	mainClient  Client // 主redis连接
	cacheClient Client // redis缓存连接
)

func createRedisClient(cfg config.RedisItem) (Client, error) {
	switch strings.ToLower(cfg.Mode) {
	case "cluster":
		return createClusterClient(cfg)
	case "sentinel":
		return createSentinelClient(cfg)
	case "standalone", "":
		return createStandaloneClient(cfg)
	default:
		return nil, fmt.Errorf("unsupported redis mode: %s", cfg.Mode)
	}
}

func createStandaloneClient(cfg config.RedisItem) (Client, error) {
	addr := cfg.Host + ":" + cfg.Port
	client := redis.NewClient(&redis.Options{
		Addr:         addr,
		Password:     cfg.Password,
		DB:           cfg.DB,
		MinIdleConns: cfg.Pool.MinIdleConns,
		MaxRetries:   cfg.Pool.MaxRetries,
		PoolSize:     cfg.Pool.PoolSize,
	})
	return client, nil
}

func createClusterClient(cfg config.RedisItem) (Client, error) {
	if len(cfg.Cluster.Addrs) == 0 {
		return nil, fmt.Errorf("cluster addrs cannot be empty")
	}

	client := redis.NewClusterClient(&redis.ClusterOptions{
		Addrs:        cfg.Cluster.Addrs,
		Password:     cfg.Cluster.Password,
		MinIdleConns: cfg.Pool.MinIdleConns,
		MaxRetries:   cfg.Pool.MaxRetries,
		PoolSize:     cfg.Pool.PoolSize,
	})
	return client, nil
}

func createSentinelClient(cfg config.RedisItem) (Client, error) {
	if cfg.Sentinel.MasterName == "" {
		return nil, fmt.Errorf("sentinel master name cannot be empty")
	}
	if len(cfg.Sentinel.SentinelAddrs) == 0 {
		return nil, fmt.Errorf("sentinel addrs cannot be empty")
	}

	client := redis.NewFailoverClient(&redis.FailoverOptions{
		MasterName:       cfg.Sentinel.MasterName,
		SentinelAddrs:    cfg.Sentinel.SentinelAddrs,
		Password:         cfg.Sentinel.Password,
		SentinelPassword: cfg.Sentinel.SentinelPassword,
		DB:               cfg.Sentinel.DB,
		MinIdleConns:     cfg.Pool.MinIdleConns,
		MaxRetries:       cfg.Pool.MaxRetries,
		PoolSize:         cfg.Pool.PoolSize,
	})
	return client, nil
}

// Open opens only the requested Redis role and verifies it before handing ownership to the caller.
func Open(ctx context.Context, settings config.RedisItem) (Client, error) {
	client, err := createRedisClient(settings)
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, errors.Join(err, client.Close())
	}
	return client, nil
}

// Initialize explicitly opens the legacy standalone clients. App opens and owns each role separately.
func Initialize(cfg *config.Config) (Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	main, err := Open(ctx, cfg.Redis.Main)
	if err != nil {
		return nil, err
	}
	cached, err := Open(ctx, cfg.Redis.Cache)
	if err != nil {
		return nil, errors.Join(err, main.Close())
	}
	prevMain, prevCache := mainClient, cacheClient
	mainClient, cacheClient = main, cached
	if prevMain != nil {
		_ = prevMain.Close()
	}
	if prevCache != nil {
		_ = prevCache.Close()
	}
	return main, nil
}

// MainClient 获取主redis实例
func MainClient() Client {
	return mainClient
}

// CacheClient 获取缓存redis实例
func CacheClient() Client {
	return cacheClient
}

func Close() error {
	var errs []error
	if mainClient != nil {
		errs = append(errs, mainClient.Close())
		mainClient = nil
	}
	if cacheClient != nil {
		errs = append(errs, cacheClient.Close())
		cacheClient = nil
	}
	return errors.Join(errs...)
}

// MainKey 构建安全key
func MainKey(key string) string {
	prefix := config.Current().Redis.Main.KeyPrefix
	if prefix != "" {
		key = prefix + ":" + key
	}
	return key
}

// CacheKey 构建缓存key
func CacheKey(key string) string {
	prefix := config.Current().Redis.Cache.KeyPrefix
	if prefix != "" {
		key = prefix + ":" + key
	}
	return key
}
