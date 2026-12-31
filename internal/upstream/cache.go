package upstream

import (
	"container/list"
	"sync"
	"time"
)

// Cache is an in-memory LRU cache with an optional expiry. Safe for
// concurrent use.
type Cache[T any] struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	order   *list.List // front = most recently used
	max     int
	ttl     time.Duration
	now     func() time.Time
}

type cacheItem[T any] struct {
	id     string
	value  T
	stored time.Time
}

// NewCache builds a cache of at most size entries (at least 1). With ttl 0
// the entries do not expire.
func NewCache[T any](size int, ttl time.Duration) *Cache[T] {
	return &Cache[T]{
		entries: make(map[string]*list.Element),
		order:   list.New(),
		max:     max(size, 1),
		ttl:     ttl,
		now:     time.Now,
	}
}

// Get returns the value stored under id unless it is missing or expired.
func (c *Cache[T]) Get(id string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	el, ok := c.entries[id]
	if !ok {
		return zero, false
	}
	item := el.Value.(*cacheItem[T])
	if c.ttl > 0 && c.now().Sub(item.stored) >= c.ttl {
		c.remove(el)
		return zero, false
	}
	c.order.MoveToFront(el)
	return item.value, true
}

// Put stores the value and evicts the least recently used entry when full.
func (c *Cache[T]) Put(id string, value T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[id]; ok {
		c.remove(el)
	} else if len(c.entries) >= c.max {
		c.remove(c.order.Back())
	}
	c.entries[id] = c.order.PushFront(&cacheItem[T]{id: id, value: value, stored: c.now()})
}

func (c *Cache[T]) remove(el *list.Element) {
	delete(c.entries, el.Value.(*cacheItem[T]).id)
	c.order.Remove(el)
}
