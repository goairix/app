package cache

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/serializer"
)

// TypedCache 基于泛型的强类型缓存，支持标签失效与单航班防击穿
type TypedCache[T any] struct {
	ns          string
	cache       contracts.Cache
	serializer  contracts.Serializer[T]
	sf          SFGroup[T]
	defaultTTL  time.Duration
	closeDriver func() error // Set only by a factory that owns its backend.
}

// NewTypedCache 创建类型缓存
func NewTypedCache[T any](namespace string, cache contracts.Cache) *TypedCache[T] {
	s := serializer.NewJSONSerializer[T]()
	if cfg := config.Current(); cfg != nil && cfg.Cache.Serializer == "msgpack" {
		s = serializer.NewMsgpackSerializer[T]()
	}
	return &TypedCache[T]{
		ns:         strings.TrimSpace(namespace),
		cache:      cache,
		serializer: s,
	}
}

func (c *TypedCache[T]) WithSerializer(serializer contracts.Serializer[T]) *TypedCache[T] {
	c.serializer = serializer
	return c
}

func (c *TypedCache[T]) WithDefaultTTL(ttl time.Duration) *TypedCache[T] {
	c.defaultTTL = ttl
	return c
}

func (c *TypedCache[T]) versionKey(tag string) string {
	return fmt.Sprintf("__cv:%s:tag:%s", c.ns, tag)
}

// tagVersionTTL bounds metadata for inactive profiles independently of load duration.
const tagVersionTTL = time.Hour

// newTagVersion starts a fresh generation after invalidation, expiry or eviction.
// Negative integers are distinct from legacy counters and accept INCR from older instances.
func newTagVersion() []byte {
	// Leave room for legacy writers to increment without reaching zero.
	return strconv.AppendInt(nil, -(1<<62)-rand.Int64N(1<<62), 10)
}

func (c *TypedCache[T]) buildKey(ctx context.Context, base string, tags []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// 标签顺序不影响缓存键，也不修改调用者传入的切片。
	tags = slices.Clone(tags)
	slices.Sort(tags)
	parts := []string{fmt.Sprintf("ns:%s", c.ns), fmt.Sprintf("k:%s", base)}
	for _, tag := range tags {
		version, err := c.cache.TagVersion(ctx, c.versionKey(tag), newTagVersion(), tagVersionTTL)
		if err != nil {
			return "", err
		}
		parts = append(parts, fmt.Sprintf("t:%s:%s", tag, version))
	}
	return strings.Join(parts, "|"), nil
}

// Get 从缓存获取
func (c *TypedCache[T]) Get(ctx context.Context, base string, tags ...string) (T, bool, error) {
	key, err := c.buildKey(ctx, base, tags)
	if err != nil {
		var zero T
		return zero, false, err
	}
	b, err := c.cache.Get(ctx, key)
	if err != nil || len(b) == 0 {
		var zero T
		return zero, false, err
	}
	val, err := c.serializer.Decode(b)
	return val, err == nil, err
}

// valueTTL bounds the lifetime of values that become unreachable when their generation expires.
func (c *TypedCache[T]) valueTTL(ttl time.Duration, tags []string) time.Duration {
	if ttl <= 0 {
		ttl = c.defaultTTL
	}
	if len(tags) > 0 && (ttl <= 0 || ttl > tagVersionTTL) {
		return tagVersionTTL
	}
	return ttl
}

// Set 写入缓存
func (c *TypedCache[T]) Set(
	ctx context.Context,
	base string,
	val T,
	ttl time.Duration,
	tags ...string,
) error {
	key, err := c.buildKey(ctx, base, tags)
	if err != nil {
		return err
	}
	b, err := c.serializer.Encode(val)
	if err != nil {
		return err
	}
	return c.cache.Set(ctx, key, b, c.valueTTL(ttl, tags))
}

// Delete 删除缓存
func (c *TypedCache[T]) Delete(ctx context.Context, base string, tags ...string) error {
	key, err := c.buildKey(ctx, base, tags)
	if err != nil {
		return err
	}
	return c.cache.Delete(ctx, key)
}

// InvalidateTags 原子替换每个标签的版本，先前的并发回填只会写入旧缓存键。
func (c *TypedCache[T]) InvalidateTags(ctx context.Context, tags ...string) error {
	for _, tag := range tags {
		if err := c.cache.Set(ctx, c.versionKey(tag), newTagVersion(), tagVersionTTL); err != nil {
			return err
		}
	}
	return nil
}

// BatchDeleteByPrefix 前缀删除（用于紧急清理，或老组件兼容）
func (c *TypedCache[T]) BatchDeleteByPrefix(ctx context.Context, prefix string) error {
	return c.cache.ScanDeleteByPrefix(ctx, prefix)
}

// GetOrLoad 旁路缓存 + 单航班防击穿
func (c *TypedCache[T]) GetOrLoad(
	ctx context.Context,
	base string,
	ttl time.Duration,
	loader func(context.Context) (T, error),
	tags ...string,
) (T, error) {
	var zero T
	key, err := c.buildKey(ctx, base, tags)
	if err != nil {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		// 无法确定当前版本时直接查源，不读取或回填可能过期的资料。
		return loader(ctx)
	}

	// 先读缓存
	if raw, err := c.cache.Get(ctx, key); err == nil && len(raw) > 0 {
		return c.serializer.Decode(raw)
	}

	// singleflight 防击穿
	val, err := c.sf.Do(ctx, key, func() (T, error) {
		// 双检：避免并发间隙重复加载
		if raw, e := c.cache.Get(ctx, key); e == nil && len(raw) > 0 {
			return c.serializer.Decode(raw)
		}

		// 真正加载
		v, e := loader(ctx)
		if e != nil {
			var z T
			return z, e
		}

		// 回写缓存
		if enc, e := c.serializer.Encode(v); e == nil {
			_ = c.cache.Set(ctx, key, enc, c.valueTTL(ttl, tags))
		}
		return v, nil
	})
	if err != nil {
		return zero, err
	}

	return val, nil
}
