package cache

import (
	"io"
	"time"

	"github.com/goairix/app/internal/infrastructure/persistence/cache/contracts"
	"github.com/goairix/app/internal/infrastructure/persistence/cache/driver"
)

// NewCacheDriver uses the initialized Redis pool or creates a private memory cache.
func NewCacheDriver(driverName string) contracts.Cache {
	if driverName == "redis" {
		return driver.NewRedisCache()
	}
	return driver.NewMemoryCache()
}

// NewTypedCacheWith constructs a private cache wrapper with an optional default TTL.
// Call Close to stop the memory cache's expiry worker immediately.
func NewTypedCacheWith[T any](driverName, namespace string, ttl time.Duration) *TypedCache[T] {
	backend := NewCacheDriver(driverName)
	c := NewTypedCache[T](namespace, backend)
	if closer, ok := backend.(io.Closer); ok {
		c.closeDriver = closer.Close
	}
	if ttl > 0 {
		c.WithDefaultTTL(ttl)
	}
	return c
}

// Close releases a factory-owned driver. Drivers injected into NewTypedCache belong to the caller.
func (c *TypedCache[T]) Close() error {
	if c.closeDriver != nil {
		return c.closeDriver()
	}
	return nil
}
