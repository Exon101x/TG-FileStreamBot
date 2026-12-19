package stream

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"EverythingSuckz/fsb/config"

	"go.uber.org/zap"
)

func TestBlockCacheByteLimitAndTTL(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewBlockCache(10, time.Minute)
	c.now = func() time.Time { return now }
	k1 := BlockKey{FileID: 1, Offset: 0, BlockSize: 4}
	k2 := BlockKey{FileID: 1, Offset: 4, BlockSize: 4}
	c.Set(k1, []byte("123456"))
	if _, ok := c.Get(k1); !ok {
		t.Fatal("first block must be cached")
	}
	c.Set(k2, []byte("abcdef"))
	if _, ok := c.Get(k1); ok {
		t.Fatal("old block must be evicted to stay within byte limit")
	}
	if got, ok := c.Get(k2); !ok || string(got) != "abcdef" {
		t.Fatalf("second block = %q ok=%v", got, ok)
	}
	tooBig := BlockKey{FileID: 2}
	c.Set(tooBig, bytes.Repeat([]byte("x"), 11))
	if _, ok := c.Get(tooBig); ok {
		t.Fatal("block larger than cache must not be stored")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := c.Get(k2); ok {
		t.Fatal("expired block must not be returned")
	}
	bytesStored, count := c.Size()
	if bytesStored != 0 || count != 0 {
		t.Fatalf("cache size after expiry = %d bytes, %d entries", bytesStored, count)
	}
}

func TestBlockCacheCoalescesConcurrentFetches(t *testing.T) {
	c := NewBlockCache(1<<20, time.Minute)
	key := BlockKey{FileID: 9, Offset: 0, BlockSize: 64}
	var calls atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([][]byte, 8)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			data, err := c.loadOrFetch(key, func() ([]byte, error) {
				calls.Add(1)
				time.Sleep(20 * time.Millisecond)
				return []byte("shared-block"), nil
			})
			if err != nil {
				t.Errorf("loadOrFetch: %v", err)
				return
			}
			results[idx] = data
		}(i)
	}
	close(start)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("fetch calls = %d, want 1", calls.Load())
	}
	for i, data := range results {
		if string(data) != "shared-block" {
			t.Fatalf("result %d = %q", i, data)
		}
	}
	if _, ok := c.Get(key); !ok {
		t.Fatal("fetched block must be stored in the cache")
	}
}

func TestBoundedPrefetch(t *testing.T) {
	if q, c := boundedPrefetch(8, 4, 64*1024); q != 4 || c != 8 {
		t.Fatalf("small blocks changed bounds: %d %d", q, c)
	}
	huge := maxPrefetchBytes + 1
	if q, c := boundedPrefetch(8, 4, huge); q != 1 || c != 1 {
		t.Fatalf("huge block bounds = %d %d, want 1 1", q, c)
	}
}

func TestSourcePipeStreamsThroughSharedBlockCache(t *testing.T) {
	oldCfg := *config.ValueOf
	t.Cleanup(func() { *config.ValueOf = oldCfg })
	config.ValueOf.StreamConcurrency = 2
	config.ValueOf.StreamBufferCount = 2
	config.ValueOf.StreamTimeoutSec = 5
	config.ValueOf.StreamMaxRetries = 2
	SetBlockCache(NewBlockCache(1<<20, time.Minute))
	t.Cleanup(func() { SetBlockCache(nil) })

	data := bytes.Repeat([]byte("0123456789abcdef"), 8*1024) // 128 KiB
	var calls atomic.Int32
	download := func(_ context.Context, offset, limit int64) ([]byte, error) {
		calls.Add(1)
		if offset >= int64(len(data)) {
			return nil, nil
		}
		end := offset + limit
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		out := make([]byte, end-offset)
		copy(out, data[offset:end])
		return out, nil
	}
	readAll := func() []byte {
		pipe, err := NewSourcePipe(context.Background(), 123, 0, int64(len(data))-1, zap.NewNop(), download)
		if err != nil {
			t.Fatalf("NewSourcePipe: %v", err)
		}
		defer pipe.Close()
		got, err := io.ReadAll(pipe)
		if err != nil {
			t.Fatalf("read pipe: %v", err)
		}
		return got
	}
	first := readAll()
	if !bytes.Equal(first, data) {
		t.Fatalf("first stream differs, got %d bytes", len(first))
	}
	firstCalls := calls.Load()
	if firstCalls == 0 {
		t.Fatal("first stream did not fetch blocks")
	}
	second := readAll()
	if !bytes.Equal(second, data) {
		t.Fatalf("second stream differs, got %d bytes", len(second))
	}
	if calls.Load() != firstCalls {
		t.Fatalf("second stream fetched blocks again: calls %d -> %d", firstCalls, calls.Load())
	}
}
