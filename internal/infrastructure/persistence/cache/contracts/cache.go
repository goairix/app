package contracts

import (
	"context"
	"time"
)

// Cache 缓存接口
type Cache interface {
	Exists(ctx context.Context, key string) (bool, error)
	Get(ctx context.Context, key string) ([]byte, error) // Err 返回可兼容为“不存在”
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	ScanDeleteByPrefix(ctx context.Context, prefix string) error
	// TagVersion atomically returns the live generation or installs seed with the given TTL.
	// It also replaces persistent generations written by older instances.
	TagVersion(ctx context.Context, key string, seed []byte, ttl time.Duration) ([]byte, error)
}
