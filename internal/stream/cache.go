package stream

import (
	"sync"
	"time"

	"EverythingSuckz/fsb/internal/metrics"

	"golang.org/x/sync/singleflight"
)

// BlockKey identifies one cached decrypted block.
type BlockKey struct {
	FileID    int64
	Offset    int64
	BlockSize int64
}

type cacheEntry struct {
	data      []byte
	expiresAt time.Time
}

// BlockCache is a byte-bounded, time-bounded shared block cache.
type BlockCache struct {
	mu       sync.Mutex
	entries  map[BlockKey]cacheEntry
	bytes    int64
	maxBytes int64
	ttl      time.Duration
	now      func() time.Time
	group    singleflight.Group
}

// NewBlockCache creates a block cache. A non-positive size disables caching.
func NewBlockCache(maxBytes int64, ttl time.Duration) *BlockCache {
	if maxBytes < 0 {
		maxBytes = 0
	}
	return &BlockCache{
		entries:  make(map[BlockKey]cacheEntry),
		maxBytes: maxBytes,
		ttl:      ttl,
		now:      func() time.Time { return time.Now() },
	}
}

var (
	cacheMu     sync.RWMutex
	globalCache *BlockCache
)

// SetBlockCache replaces the shared cache.
func SetBlockCache(c *BlockCache) {
	cacheMu.Lock()
	globalCache = c
	cacheMu.Unlock()
}

// CurrentBlockCache returns the shared cache, or nil when caching is off.
func CurrentBlockCache() *BlockCache {
	cacheMu.RLock()
	defer cacheMu.RUnlock()
	return globalCache
}

// ConfigureBlockCache builds the cache from config values.
func ConfigureBlockCache(sizeMB int, ttlSeconds int) *BlockCache {
	if sizeMB <= 0 || ttlSeconds <= 0 {
		SetBlockCache(nil)
		return nil
	}
	c := NewBlockCache(int64(sizeMB)<<20, time.Duration(ttlSeconds)*time.Second)
	SetBlockCache(c)
	return c
}

// Get returns a cached block.
func (c *BlockCache) Get(key BlockKey) ([]byte, bool) {
	if c == nil || c.maxBytes <= 0 || c.ttl <= 0 {
		return nil, false
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		c.bytes -= int64(len(entry.data))
		delete(c.entries, key)
		return nil, false
	}
	out := make([]byte, len(entry.data))
	copy(out, entry.data)
	return out, true
}

// Set stores a block if it fits in the byte budget.
func (c *BlockCache) Set(key BlockKey, data []byte) {
	if c == nil || c.maxBytes <= 0 || c.ttl <= 0 || len(data) == 0 {
		return
	}
	if int64(len(data)) > c.maxBytes {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		c.bytes -= int64(len(old.data))
		delete(c.entries, key)
	}
	c.evictLocked(now, int64(len(data)))
	cp := make([]byte, len(data))
	copy(cp, data)
	c.entries[key] = cacheEntry{data: cp, expiresAt: now.Add(c.ttl)}
	c.bytes += int64(len(cp))
}

func (c *BlockCache) evictLocked(now time.Time, need int64) {
	for key, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			c.bytes -= int64(len(entry.data))
			delete(c.entries, key)
		}
	}
	for c.bytes+need > c.maxBytes && len(c.entries) > 0 {
		var oldestKey BlockKey
		var oldest time.Time
		first := true
		for key, entry := range c.entries {
			if first || entry.expiresAt.Before(oldest) {
				oldestKey = key
				oldest = entry.expiresAt
				first = false
			}
		}
		if first {
			break
		}
		c.bytes -= int64(len(c.entries[oldestKey].data))
		delete(c.entries, oldestKey)
	}
}

// Size returns stored bytes and entry count.
func (c *BlockCache) Size() (int64, int) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes, len(c.entries)
}

func (c *BlockCache) loadOrFetch(key BlockKey, fetch func() ([]byte, error)) ([]byte, error) {
	if data, ok := c.Get(key); ok {
		if metrics.Default != nil {
			metrics.Default.CacheHits.Inc()
		}
		return data, nil
	}
	if metrics.Default != nil {
		metrics.Default.CacheMisses.Inc()
	}
	flightKey := keyString(key)
	value, err, _ := c.group.Do(flightKey, func() (any, error) {
		if data, ok := c.Get(key); ok {
			return data, nil
		}
		data, err := fetch()
		if err != nil {
			return nil, err
		}
		c.Set(key, data)
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	data, _ := value.([]byte)
	if data == nil {
		return nil, nil
	}
	out := make([]byte, len(data))
	copy(out, data)
	return out, nil
}

func keyString(key BlockKey) string {
	const hex = "0123456789abcdef"
	buf := make([]byte, 0, 48)
	appendInt := func(v int64) {
		if v < 0 {
			buf = append(buf, '-')
			v = -v
		}
		var tmp [20]byte
		i := len(tmp)
		if v == 0 {
			i--
			tmp[i] = '0'
		}
		for v > 0 {
			i--
			tmp[i] = byte('0' + v%10)
			v /= 10
		}
		buf = append(buf, tmp[i:]...)
	}
	appendInt(key.FileID)
	buf = append(buf, ':')
	appendInt(key.Offset)
	buf = append(buf, ':')
	appendInt(key.BlockSize)
	_ = hex
	return string(buf)
}
