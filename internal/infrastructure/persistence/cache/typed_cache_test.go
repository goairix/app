package cache

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
)

func TestTagGeneration(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			backend := driver.NewMemoryCache()
			defer func() { require.NoError(t, backend.Close()) }()
			testTagGeneration(t, backend)
			cache := NewTypedCache[string]("user", backend)
			ctx := t.Context()
			require.NoError(t, cache.Set(ctx, "id", "no explicit TTL", 0, "profile"))
			oldKey, err := cache.buildKey(ctx, "id", []string{"profile"})
			require.NoError(t, err)
			require.NoError(t, cache.InvalidateTags(ctx, "profile"))
			// Advancing the virtual clock also runs the driver's expiry scans.
			time.Sleep(tagVersionTTL + time.Minute)
			for _, key := range []string{cache.versionKey("profile"), oldKey} {
				exists, err := backend.Exists(ctx, key)
				require.NoError(t, err)
				require.False(t, exists)
			}
		})
	})
	t.Run("redis", func(t *testing.T) {
		addr := os.Getenv("APP_TEST_REDIS_ADDR")
		if addr == "" {
			t.Skip("APP_TEST_REDIS_ADDR is unset")
		}
		client := redis.NewClient(&redis.Options{Addr: addr})
		t.Cleanup(func() { require.NoError(t, client.Close()) })
		prefix := uuid.NewString()
		backend := driver.NewRedisWithClient(client, prefix)
		testTagGeneration(t, backend)

		ctx := t.Context()
		key := prefix + ":__cv:user:tag:profile"
		ttl, err := client.PTTL(ctx, key).Result()
		require.NoError(t, err)
		require.Positive(t, ttl)
		require.LessOrEqual(t, ttl, tagVersionTTL)
		// An older process can still invalidate a generation installed by the new driver.
		require.NoError(t, client.Incr(ctx, key).Err())
		_, hit, err := NewTypedCache[string]("user", backend).Get(ctx, "id", "profile")
		require.NoError(t, err)
		require.False(t, hit)
	})
}

// testTagGeneration exercises the shared store with independent reader and writer instances.
func testTagGeneration(t *testing.T, backend contracts.Cache) {
	t.Helper()
	ctx := t.Context()
	reader := NewTypedCache[string]("user", backend)
	writer := NewTypedCache[string]("user", backend)
	key := reader.versionKey("profile")
	// A legacy persistent counter and stale zero-generation data may survive a deployment.
	require.NoError(t, backend.Set(ctx, key, []byte("1"), 0))
	for _, generation := range []string{"0", "1"} {
		err := backend.Set(
			ctx,
			"ns:user|k:id|t:profile:"+generation,
			[]byte(`"legacy"`),
			time.Minute,
		)
		require.NoError(t, err)
	}

	var updateErr error
	read, err := reader.GetOrLoad(ctx, "id", time.Minute, func(ctx context.Context) (string, error) {
		// A write invalidates the snapshot, then eviction removes the replacement generation.
		if updateErr = writer.InvalidateTags(ctx, "profile"); updateErr == nil {
			updateErr = backend.Delete(ctx, key)
		}
		return "stale snapshot", nil
	}, "profile")
	require.NoError(t, updateErr)
	require.NoError(t, err)
	require.Equal(t, "stale snapshot", read)
	read, err = reader.GetOrLoad(ctx, "id", time.Minute, func(context.Context) (string, error) {
		return "fresh snapshot", nil
	}, "profile")
	require.NoError(t, err)
	require.Equal(t, "fresh snapshot", read)
	shared, hit, err := writer.Get(ctx, "id", "profile")
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, read, shared)
}

type blockedTagStore struct {
	contracts.Cache
	tagContext chan context.Context
}

func (s blockedTagStore) TagVersion(ctx context.Context, _ string, _ []byte, _ time.Duration) ([]byte, error) {
	s.tagContext <- ctx
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestTagLookupUsesRequestContext(t *testing.T) {
	store := blockedTagStore{tagContext: make(chan context.Context, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cache := NewTypedCache[string]("user", store)
	result := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(ctx, "id", time.Minute, func(context.Context) (string, error) {
			return "", errors.New("loader called after canceled tag lookup")
		}, "profile")
		result <- err
	}()
	require.Same(t, ctx, <-store.tagContext)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
}
