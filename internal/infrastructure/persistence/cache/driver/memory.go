package driver

import (
	"context"
	"strings"
	"sync"
	"time"
	"weak"
)

type memoryItem struct {
	val      []byte
	expireAt time.Time
}

// Memory 内存驱动
type Memory struct {
	mu     sync.RWMutex
	items  map[string]memoryItem
	gcStop chan struct{}
	done   chan struct{}
	once   sync.Once
}

// NewMemoryCache creates a cache with periodic expiry. Close stops its worker immediately.
func NewMemoryCache() *Memory {
	mb := &Memory{
		items:  make(map[string]memoryItem, 1024),
		gcStop: make(chan struct{}),
		done:   make(chan struct{}),
	}
	// The scanner must not keep an abandoned cache and its contents alive.
	go scanExpired(weak.Make(mb), mb.gcStop, mb.done)
	return mb
}

func (m *Memory) Exists(_ context.Context, key string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.items[key]
	if !ok {
		return false, nil
	}
	if !it.expireAt.IsZero() && time.Now().After(it.expireAt) {
		return false, nil
	}
	return true, nil
}

func (m *Memory) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.items[key]
	if !ok {
		return nil, nil
	}
	if !it.expireAt.IsZero() && time.Now().After(it.expireAt) {
		return nil, nil
	}
	return it.val, nil
}

func (m *Memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	exp := time.Time{}
	if ttl > 0 {
		exp = time.Now().Add(ttl)
	}
	m.items[key] = memoryItem{
		val:      val,
		expireAt: exp,
	}
	return nil
}

func (m *Memory) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (m *Memory) ScanDeleteByPrefix(_ context.Context, prefix string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.items {
		if strings.HasPrefix(k, prefix) {
			delete(m.items, k)
		}
	}
	return nil
}

func (m *Memory) TagVersion(_ context.Context, key string, seed []byte, ttl time.Duration) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if it, ok := m.items[key]; ok && now.Before(it.expireAt) {
		return it.val, nil
	}
	m.items[key] = memoryItem{
		val:      seed,
		expireAt: now.Add(ttl),
	}
	return seed, nil
}

// Close stops expiry scans before releasing the profile cache.
func (m *Memory) Close() error {
	m.once.Do(func() {
		close(m.gcStop)
		<-m.done
	})
	return nil
}

func scanExpired(owner weak.Pointer[Memory], stop <-chan struct{}, done chan<- struct{}) {
	ticker := time.NewTicker(time.Minute)
	defer close(done)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			m := owner.Value()
			if m == nil {
				return
			}
			m.mu.Lock()
			for k, it := range m.items {
				if !it.expireAt.IsZero() && now.After(it.expireAt) {
					delete(m.items, k)
				}
			}
			m.mu.Unlock()
		case <-stop:
			return
		}
	}
}
