package driver

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/goairix/app/internal/infrastructure/config"
	infraRedis "github.com/goairix/app/internal/infrastructure/pkg/redis"
)

// Redis redis驱动
type Redis struct {
	client    redis.UniversalClient
	keyPrefix string
}

// NewRedisCache borrows the clients opened explicitly by redis.Initialize.
func NewRedisCache() *Redis {
	return NewRedisWithClient(infraRedis.CacheClient(), config.Current().Redis.Cache.KeyPrefix)
}

// NewRedisWithClient binds profile caching to the acquired connection and startup key prefix.
func NewRedisWithClient(client redis.UniversalClient, prefix string) *Redis {
	return &Redis{
		client:    client,
		keyPrefix: prefix,
	}
}

func (r *Redis) Exists(ctx context.Context, key string) (bool, error) {
	v, err := r.client.Exists(ctx, r.key(key)).Result()
	return v > 0 && err == nil, err
}

func (r *Redis) Get(ctx context.Context, key string) ([]byte, error) {
	s, err := r.client.Get(ctx, r.key(key)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	return s, err
}

func (r *Redis) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return r.client.Set(ctx, r.key(key), val, ttl).Err()
}

func (r *Redis) Delete(ctx context.Context, key string) error {
	return r.client.Unlink(ctx, r.key(key)).Err()
}

func (r *Redis) ScanDeleteByPrefix(ctx context.Context, prefix string) error {
	pattern := r.key(prefix) + "*"
	if cluster, ok := r.client.(*redis.ClusterClient); ok {
		return cluster.ForEachMaster(ctx, func(masterCtx context.Context, master *redis.Client) error {
			return scanUnlinkClient(masterCtx, master, pattern, true)
		})
	}
	return scanUnlinkClient(ctx, r.client, pattern, false)
}

func scanUnlinkClient(ctx context.Context, client redis.Cmdable, pattern string, perKeyPipeline bool) error {
	var cursor uint64
	for {
		keys, next, err := client.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if perKeyPipeline {
				// Cluster 单个 master 仍管理多个 hash slot，多键 UNLINK 会触发 CROSSSLOT，改用单键 pipeline。
				pipe := client.Pipeline()
				for _, k := range keys {
					pipe.Unlink(ctx, k)
				}
				if _, err = pipe.Exec(ctx); err != nil {
					return err
				}
			} else if err = client.Unlink(ctx, keys...).Err(); err != nil {
				return err
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return nil
}

// A single Redis operation elects one generation across instances, including on legacy keys.
var tagVersionScript = redis.NewScript(`
if redis.call('PTTL', KEYS[1]) >= 0 then
	return redis.call('GET', KEYS[1])
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return ARGV[1]
`)

func (r *Redis) TagVersion(ctx context.Context, key string, seed []byte, ttl time.Duration) ([]byte, error) {
	version, err := tagVersionScript.Run(
		ctx,
		r.client,
		[]string{r.key(key)},
		seed,
		ttl.Milliseconds(),
	).Text()
	return []byte(version), err
}

func (r *Redis) key(key string) string {
	return r.keyPrefix + ":" + key
}
