package cache

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis redis缓存
type Redis struct {
	client    redis.UniversalClient
	keyPrefix string
}

// NewRedisWithClient 使用redis连接创建缓存实例
func NewRedisWithClient(redisClient redis.UniversalClient, keyPrefix string) Cache {
	return &Redis{
		client:    redisClient,
		keyPrefix: keyPrefix,
	}
}

func (redis *Redis) key(key string) string {
	if redis.keyPrefix == "" {
		return key
	}
	return fmt.Sprintf("%s:%s", redis.keyPrefix, key)
}

func (redis *Redis) Get(ctx context.Context, key string) (string, error) {
	return redis.client.Get(ctx, redis.key(key)).Result()
}

func (redis *Redis) Put(ctx context.Context, key, value string, expiration time.Duration) error {
	return redis.client.Set(ctx, redis.key(key), value, expiration).Err()
}
