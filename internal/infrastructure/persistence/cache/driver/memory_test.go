package driver

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"github.com/stretchr/testify/require"
)

func TestAbandonedMemoryCacheStopsScanning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ref, done := func() (weak.Pointer[Memory], <-chan struct{}) {
			m := NewMemoryCache()
			return weak.Make(m), m.done
		}()
		synctest.Wait()
		runtime.GC()
		if m := ref.Value(); m != nil {
			require.NoError(t, m.Close())
			t.Fatal("expiry worker retained an abandoned cache")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("expiry worker outlived its next scan")
		}
	})
}

func TestMemoryCacheBoundedAndConcurrentTagVersion(t *testing.T) {
	m := NewMemoryCache()
	m.maxEntriesPerSh = 8
	defer func() { require.NoError(t, m.Close()) }()

	ctx := context.Background()
	for i := range 2000 {
		require.NoError(t, m.Set(ctx, fmt.Sprintf("k-%d", i), []byte("v"), time.Minute))
	}
	var total int
	for i := range m.shards {
		s := &m.shards[i]
		s.mu.RLock()
		require.LessOrEqual(t, len(s.items), m.maxEntriesPerSh)
		total += len(s.items)
		s.mu.RUnlock()
	}
	require.LessOrEqual(t, total, memoryShardCount*m.maxEntriesPerSh)

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				ver, err := m.TagVersion(ctx, "tag:user:1", []byte("v1"), time.Hour)
				require.NoError(t, err)
				require.NotEmpty(t, ver)
			}
		}()
	}
	wg.Wait()
}
