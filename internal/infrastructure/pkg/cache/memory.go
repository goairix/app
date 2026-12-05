package cache

import (
	"context"
	"sync"
	"time"
)

type item struct {
	value   string
	expires time.Time
}

// MemoryCache expires tokens on access, without a background task to stop.
type MemoryCache struct{ items sync.Map }

func NewMemoryCache() Cache { return &MemoryCache{} }

func (c *MemoryCache) Get(_ context.Context, key string) (string, error) {
	found, ok := c.items.Load(key)
	if !ok {
		return "", ErrKeyNotExist
	}
	v := found.(item)
	if !v.expires.IsZero() && !time.Now().Before(v.expires) {
		c.items.CompareAndDelete(key, v)
		return "", ErrKeyExpired
	}
	return v.value, nil
}

func (c *MemoryCache) Put(_ context.Context, key, value string, ttl time.Duration) error {
	v := item{value: value}
	if ttl != 0 {
		v.expires = time.Now().Add(ttl)
	}
	c.items.Store(key, v)
	return nil
}
