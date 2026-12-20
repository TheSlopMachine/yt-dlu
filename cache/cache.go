// Package cache provides bounded, concurrency-safe TTL/LRU caches and
// context-aware singleflight request coalescing.
package cache

import (
	"container/list"
	"sync"
	"time"
)

// Entry holds a cached value and its expiration metadata.
type Entry struct {
	Value     []byte
	ETag      string
	ExpiresAt time.Time
	StoredAt  time.Time
}

// Store is a bounded, concurrency-safe TTL/LRU byte cache.
type Store interface {
	Get(key string) (Entry, bool)
	Set(key string, entry Entry)
	Delete(key string)
	Clear()
	Len() int
}

// Options configures a MemoryStore.
type Options struct {
	MaxEntries int
	MaxBytes   int64
	DefaultTTL time.Duration
	Clock      func() time.Time
}

const (
	defaultMaxEntries = 512
	defaultMaxBytes   = 16 << 20 // 16 MiB
	defaultTTL        = 5 * time.Minute
)

type memoryNode struct {
	key   string
	entry Entry
	size  int64
}

// MemoryStore is an in-memory bounded TTL/LRU implementation of Store.
type MemoryStore struct {
	mutex      sync.Mutex
	maxEntries int
	maxBytes   int64
	defaultTTL time.Duration
	clock      func() time.Time

	totalBytes int64
	entries    map[string]*list.Element
	order      *list.List // front = most recently used, back = least recently used
}

// NewMemoryStore creates a MemoryStore with explicit bounds.
// Zero values in options receive conservative defaults.
func NewMemoryStore(options Options) *MemoryStore {
	maxEntries := options.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}
	maxBytes := options.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	ttl := options.DefaultTTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	clock := options.Clock
	if clock == nil {
		clock = time.Now
	}
	return &MemoryStore{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		defaultTTL: ttl,
		clock:      clock,
		entries:    make(map[string]*list.Element, min(maxEntries, 64)),
		order:      list.New(),
	}
}

// Get returns a cloned Entry when key exists and has not expired.
func (store *MemoryStore) Get(key string) (Entry, bool) {
	store.mutex.Lock()
	defer store.mutex.Unlock()

	element, found := store.entries[key]
	if !found {
		return Entry{}, false
	}
	node := element.Value.(*memoryNode)
	now := store.clock()
	if !node.entry.ExpiresAt.IsZero() && !now.Before(node.entry.ExpiresAt) {
		store.removeElement(element)
		return Entry{}, false
	}
	store.order.MoveToFront(element)
	return cloneEntry(node.entry), true
}

// Set stores a cloned Entry and evicts expired or least-recently-used entries
// until both entry count and byte budgets are satisfied. Entries larger than
// MaxBytes are ignored so a single response never flushes the cache.
func (store *MemoryStore) Set(key string, entry Entry) {
	size := int64(len(entry.Value))
	if size > store.maxBytes {
		return
	}
	now := store.clock()
	copied := cloneEntry(entry)
	if copied.StoredAt.IsZero() {
		copied.StoredAt = now
	}
	if copied.ExpiresAt.IsZero() {
		copied.ExpiresAt = now.Add(store.defaultTTL)
	}
	if !now.Before(copied.ExpiresAt) {
		store.Delete(key)
		return
	}

	store.mutex.Lock()
	defer store.mutex.Unlock()

	if existing, found := store.entries[key]; found {
		node := existing.Value.(*memoryNode)
		store.totalBytes -= node.size
		node.entry = copied
		node.size = size
		store.totalBytes += size
		store.order.MoveToFront(existing)
	} else {
		node := &memoryNode{
			key:   key,
			entry: copied,
			size:  size,
		}
		element := store.order.PushFront(node)
		store.entries[key] = element
		store.totalBytes += size
	}

	store.evictExpiredLocked(now)
	for len(store.entries) > store.maxEntries || store.totalBytes > store.maxBytes {
		oldest := store.order.Back()
		if oldest == nil {
			break
		}
		store.removeElement(oldest)
	}
}

// Delete removes key from the cache if present.
func (store *MemoryStore) Delete(key string) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	if element, found := store.entries[key]; found {
		store.removeElement(element)
	}
}

// Clear removes every entry from the cache.
func (store *MemoryStore) Clear() {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	store.entries = make(map[string]*list.Element)
	store.order.Init()
	store.totalBytes = 0
}

// Len returns the number of entries currently stored (including not-yet-swept expired ones).
func (store *MemoryStore) Len() int {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return len(store.entries)
}

// Bytes returns the total cached payload size in bytes.
func (store *MemoryStore) Bytes() int64 {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return store.totalBytes
}

func (store *MemoryStore) evictExpiredLocked(now time.Time) {
	for element := store.order.Back(); element != nil; {
		previous := element.Prev()
		node := element.Value.(*memoryNode)
		if !node.entry.ExpiresAt.IsZero() && !now.Before(node.entry.ExpiresAt) {
			store.removeElement(element)
		}
		element = previous
	}
}

func (store *MemoryStore) removeElement(element *list.Element) {
	node := element.Value.(*memoryNode)
	store.order.Remove(element)
	delete(store.entries, node.key)
	store.totalBytes -= node.size
}

func cloneEntry(entry Entry) Entry {
	copied := entry
	if entry.Value != nil {
		copied.Value = make([]byte, len(entry.Value))
		copy(copied.Value, entry.Value)
	}
	return copied
}
