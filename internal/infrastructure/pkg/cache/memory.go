package cache

import (
	"context"
	"sync"
	"time"
)

const defaultMemoryCacheLimit = 4096

type item struct {
	value   string
	expires time.Time
}

// MemoryCache expires entries on access and bounds capacity on write without a background worker.
type MemoryCache struct {
	mu         sync.RWMutex
	items      map[string]item
	maxEntries int
}

func NewMemoryCache() Cache {
	return &MemoryCache{
		items:      make(map[string]item, 16),
		maxEntries: defaultMemoryCacheLimit,
	}
}

func (c *MemoryCache) Get(_ context.Context, key string) (string, error) {
	c.mu.RLock()
	v, ok := c.items[key]
	c.mu.RUnlock()
	if !ok {
		return "", ErrKeyNotExist
	}
	if !v.expires.IsZero() && !time.Now().Before(v.expires) {
		c.mu.Lock()
		if cur, exists := c.items[key]; exists && cur == v {
			delete(c.items, key)
		}
		c.mu.Unlock()
		return "", ErrKeyExpired
	}
	return v.value, nil
}

func (c *MemoryCache) Put(_ context.Context, key, value string, ttl time.Duration) error {
	if ttl < 0 {
		c.mu.Lock()
		delete(c.items, key)
		c.mu.Unlock()
		return nil
	}
	now := time.Now()
	v := item{value: value}
	if ttl > 0 {
		v.expires = now.Add(ttl)
	}
	c.mu.Lock()
	if c.items == nil {
		c.items = make(map[string]item, 16)
	}
	limit := c.maxEntries
	if limit <= 0 {
		limit = defaultMemoryCacheLimit
	}
	if _, exists := c.items[key]; !exists && len(c.items) >= limit {
		for k, existing := range c.items {
			if !existing.expires.IsZero() && !now.Before(existing.expires) {
				delete(c.items, k)
			}
		}
		if len(c.items) >= limit {
			evict := max(1, limit/8)
			for k := range c.items {
				delete(c.items, k)
				evict--
				if evict == 0 {
					break
				}
			}
		}
	}
	c.items[key] = v
	c.mu.Unlock()
	return nil
}
