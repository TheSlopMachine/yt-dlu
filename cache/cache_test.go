package cache_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheSlopMachine/yt-dlu/cache"
)

func TestMemoryStoreTTLEvictionAndIsolation(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	store := cache.NewMemoryStore(cache.Options{
		MaxEntries: 2,
		MaxBytes:   10,
		DefaultTTL: 30 * time.Second,
		Clock:      func() time.Time { return now },
	})

	original := []byte("1234")
	store.Set("a", cache.Entry{Value: original})
	original[0] = 'X'

	got, found := store.Get("a")
	if !found || string(got.Value) != "1234" {
		t.Fatalf("expected isolated cached value 1234, got %q (found=%v)", string(got.Value), found)
	}

	store.Set("b", cache.Entry{Value: []byte("5678")})
	// Access "a" so "b" becomes least recently used.
	store.Get("a")
	store.Set("c", cache.Entry{Value: []byte("90")})

	if _, found := store.Get("b"); found {
		t.Fatal("expected LRU entry b to be evicted")
	}
	if _, found := store.Get("a"); !found {
		t.Fatal("expected recently used entry a to remain")
	}

	// Oversized entry is ignored rather than clearing cache.
	store.Set("huge", cache.Entry{Value: []byte("0123456789ABCDEF")})
	if store.Len() != 2 {
		t.Fatalf("expected oversized entry ignored, len=%d", store.Len())
	}

	// TTL expiration.
	now = now.Add(31 * time.Second)
	if _, found := store.Get("a"); found {
		t.Fatal("expected entry a to expire")
	}
}

func TestSingleflightGroupCoalescingAndCancel(t *testing.T) {
	var group cache.Group
	var executions atomic.Int32
	var sharedCount atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	var waitGroup sync.WaitGroup
	results := make([]string, 5)
	errs := make([]error, 5)

	// Start leader first so it holds the active key while followers join.
	waitGroup.Add(1)
	go func() {
		defer waitGroup.Done()
		value, shared, err := group.Do(context.Background(), "key", func(ctx context.Context) (any, error) {
			if executions.Add(1) == 1 {
				close(started)
			}
			<-release
			return "shared", nil
		})
		if shared {
			sharedCount.Add(1)
		}
		errs[0] = err
		if value != nil {
			results[0] = value.(string)
		}
	}()

	<-started

	for index := 1; index < 5; index++ {
		waitGroup.Add(1)
		go func(slot int) {
			defer waitGroup.Done()
			value, shared, err := group.Do(context.Background(), "key", func(ctx context.Context) (any, error) {
				executions.Add(1)
				return "unexpected", nil
			})
			if shared {
				sharedCount.Add(1)
			}
			errs[slot] = err
			if value != nil {
				results[slot] = value.(string)
			}
		}(index)
	}

	// Give follower goroutines a moment to register on the active call before releasing it.
	time.Sleep(25 * time.Millisecond)

	canceledContext, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := group.Do(canceledContext, "key", func(ctx context.Context) (any, error) {
		return "never", nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for canceled caller, got %v", err)
	}

	close(release)
	waitGroup.Wait()

	if executions.Load() != 1 {
		t.Fatalf("expected exactly 1 execution, got %d", executions.Load())
	}
	if sharedCount.Load() != 4 {
		t.Fatalf("expected 4 shared callers, got %d", sharedCount.Load())
	}
	for index := range 5 {
		if errs[index] != nil || results[index] != "shared" {
			t.Fatalf("caller %d got (%q, %v)", index, results[index], errs[index])
		}
	}
}
