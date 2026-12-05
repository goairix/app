package driver

import (
	"runtime"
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
