package couriers

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// Cache is the small key-value store the package keeps state in: carriers' reference lists
// (SideUp's areas, Bosta's cities…, kept a day), the router's cooldowns, and the status codes
// the [StatusLearner] has seen. The default is [NewMemoryCache]; back it with Redis or a database
// table to share it between processes. A ttl of 0 keeps the value until it is deleted.
type Cache interface {
	Get(ctx context.Context, key string) (value []byte, ok bool)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration)
	Delete(ctx context.Context, key string)
}

// MemoryCache is an in-process [Cache] with expiry, safe for concurrent use.
type MemoryCache struct {
	mu      sync.Mutex
	entries map[string]memoryEntry
	now     func() time.Time
}

type memoryEntry struct {
	value   []byte
	expires time.Time
}

// NewMemoryCache is an empty in-process cache.
func NewMemoryCache() *MemoryCache {
	return &MemoryCache{entries: map[string]memoryEntry{}, now: time.Now}
}

// Get returns the value unless it is missing or expired.
func (c *MemoryCache) Get(_ context.Context, key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !entry.expires.IsZero() && !c.now().Before(entry.expires) {
		delete(c.entries, key)
		return nil, false
	}
	return append([]byte(nil), entry.value...), true
}

// Set stores the value for ttl (0: until deleted).
func (c *MemoryCache) Set(_ context.Context, key string, value []byte, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := memoryEntry{value: append([]byte(nil), value...)}
	if ttl > 0 {
		entry.expires = c.now().Add(ttl)
	}
	c.entries[key] = entry
}

// Delete removes the value.
func (c *MemoryCache) Delete(_ context.Context, key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

// cacheGetJSON reads a JSON value from the cache into out; false when missing or unreadable.
func cacheGetJSON(ctx context.Context, cache Cache, key string, out any) bool {
	raw, ok := cache.Get(ctx, key)
	if !ok {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

func cacheSetJSON(ctx context.Context, cache Cache, key string, value any, ttl time.Duration) {
	if raw, err := json.Marshal(value); err == nil {
		cache.Set(ctx, key, raw, ttl)
	}
}
