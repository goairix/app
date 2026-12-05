package cache

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLegacyFactoryOwnsItsMemoryCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewTypedCacheWith[int]("memory", "legacy", time.Second)
		require.NotNil(t, c.closeDriver)
		require.Nil(t, NewTypedCache[int]("borrowed", c.cache).closeDriver)
		ctx := t.Context()
		require.NoError(t, c.Set(ctx, "key", 42, 0))
		value, ok, err := c.Get(ctx, "key")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, 42, value)
		time.Sleep(2 * time.Second)
		_, ok, err = c.Get(ctx, "key")
		require.NoError(t, err)
		require.False(t, ok)
		require.NoError(t, c.Close())
		require.NoError(t, c.Close())
	})
}
