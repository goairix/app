package driver

import (
	"context"
	"strings"
	"sync"
	"time"
	"weak"
)

const (
	memoryShardCount        = 64
	defaultMaxEntriesPerShd = 1024 // 64 * 1024 = 65536 entries default upper bound
)

type memoryItem struct {
	val      []byte
	expireAt time.Time
}

type memoryShard struct {
	mu    sync.RWMutex
	items map[string]memoryItem
	peak  int
}

// Memory 内存驱动，使用分片读写锁、有界容量和周期性过期回收。
type Memory struct {
	shards          [memoryShardCount]memoryShard
	maxEntriesPerSh int
	gcStop          chan struct{}
	done            chan struct{}
	once            sync.Once
}

// NewMemoryCache creates a bounded sharded cache with periodic expiry. Close stops its worker immediately.
func NewMemoryCache() *Memory {
	mb := &Memory{
		maxEntriesPerSh: defaultMaxEntriesPerShd,
		gcStop:          make(chan struct{}),
		done:            make(chan struct{}),
	}
	for i := range mb.shards {
		mb.shards[i].items = make(map[string]memoryItem, 16)
	}
	// The scanner must not keep an abandoned cache and its contents alive.
	go scanExpired(weak.Make(mb), mb.gcStop, mb.done)
	return mb
}

func (m *Memory) shardFor(key string) *memoryShard {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 1099511628211
	}
	return &m.shards[h&(memoryShardCount-1)]
}

func (m *Memory) Exists(_ context.Context, key string) (bool, error) {
	s := m.shardFor(key)
	s.mu.RLock()
	it, ok := s.items[key]
	s.mu.RUnlock()
	if !ok {
		return false, nil
	}
	if !it.expireAt.IsZero() && time.Now().After(it.expireAt) {
		return false, nil
	}
	return true, nil
}

func (m *Memory) Get(_ context.Context, key string) ([]byte, error) {
	s := m.shardFor(key)
	s.mu.RLock()
	it, ok := s.items[key]
	s.mu.RUnlock()
	if !ok {
		return nil, nil
	}
	if !it.expireAt.IsZero() && time.Now().After(it.expireAt) {
		return nil, nil
	}
	return it.val, nil
}

func (m *Memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) error {
	now := time.Now()
	exp := time.Time{}
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	s := m.shardFor(key)
	s.mu.Lock()
	m.putLocked(s, key, memoryItem{val: val, expireAt: exp}, now)
	s.mu.Unlock()
	return nil
}

func (m *Memory) putLocked(s *memoryShard, key string, it memoryItem, now time.Time) {
	if _, exists := s.items[key]; !exists && m.maxEntriesPerSh > 0 && len(s.items) >= m.maxEntriesPerSh {
		// 先清理本分片已过期条目，避免误淘汰有效数据。
		for k, existing := range s.items {
			if !existing.expireAt.IsZero() && now.After(existing.expireAt) {
				delete(s.items, k)
			}
		}
		// 若仍超限，淘汰少量条目保证内存有界。
		if len(s.items) >= m.maxEntriesPerSh {
			evictTarget := max(1, m.maxEntriesPerSh/8)
			for k := range s.items {
				delete(s.items, k)
				evictTarget--
				if evictTarget == 0 {
					break
				}
			}
		}
	}
	s.items[key] = it
	if len(s.items) > s.peak {
		s.peak = len(s.items)
	}
}

func (m *Memory) Delete(_ context.Context, key string) error {
	s := m.shardFor(key)
	s.mu.Lock()
	delete(s.items, key)
	s.mu.Unlock()
	return nil
}

func (m *Memory) ScanDeleteByPrefix(_ context.Context, prefix string) error {
	for i := range m.shards {
		s := &m.shards[i]
		s.mu.Lock()
		for k := range s.items {
			if strings.HasPrefix(k, prefix) {
				delete(s.items, k)
			}
		}
		s.mu.Unlock()
	}
	return nil
}

func (m *Memory) TagVersion(_ context.Context, key string, seed []byte, ttl time.Duration) ([]byte, error) {
	now := time.Now()
	s := m.shardFor(key)

	// 读锁快路径：命中未过期版本时无需竞争写锁。
	s.mu.RLock()
	if it, ok := s.items[key]; ok && now.Before(it.expireAt) {
		s.mu.RUnlock()
		return it.val, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	now = time.Now()
	if it, ok := s.items[key]; ok && now.Before(it.expireAt) {
		return it.val, nil
	}
	m.putLocked(s, key, memoryItem{
		val:      seed,
		expireAt: now.Add(ttl),
	}, now)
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
			for i := range m.shards {
				s := &m.shards[i]
				s.mu.Lock()
				for k, it := range s.items {
					if !it.expireAt.IsZero() && now.After(it.expireAt) {
						delete(s.items, k)
					}
				}
				// 当分片经历流量峰值后条目显著回落，重建 map 释放历史 bucket 内存。
				if s.peak >= 256 && len(s.items) <= s.peak/4 {
					compacted := make(map[string]memoryItem, max(16, len(s.items)*2))
					for k, it := range s.items {
						compacted[k] = it
					}
					s.items = compacted
					s.peak = len(compacted)
				}
				s.mu.Unlock()
			}
		case <-stop:
			return
		}
	}
}
