// Thread-safe bounded LRU Cache implementation storing uncompressed SSTable data blocks in RAM.
package cache

import (
	"container/list"
	"sync"
)

// LRUCache implements Cache.
type LRUCache struct {
	mu       sync.Mutex
	capacity int
	usage    int
	list     *list.List
	items    map[string]*list.Element
	hits     uint64
	misses   uint64
}

type entry struct {
	key   string
	value []byte
	size  int
}

func NewLRUCache(capacity int) *LRUCache {
	return &LRUCache{
		capacity: capacity,
		list:     list.New(),
		items:    make(map[string]*list.Element),
	}
}

func (c *LRUCache) Get(key string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[key]; ok {
		c.hits++
		c.list.MoveToFront(elem)
		return elem.Value.(*entry).value
	}
	c.misses++
	return nil
}

func (c *LRUCache) Put(key string, value []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Update existing
	if elem, ok := c.items[key]; ok {
		c.list.MoveToFront(elem)
		ent := elem.Value.(*entry)
		c.usage -= ent.size
		ent.value = value
		ent.size = len(value)
		c.usage += ent.size
		c.evict()
		return
	}

	size := len(value)
	ent := &entry{key: key, value: value, size: size}
	elem := c.list.PushFront(ent)
	c.items[key] = elem
	c.usage += size

	c.evict()
}

func (c *LRUCache) evict() {
	for c.usage > c.capacity && c.list.Len() > 0 {
		elem := c.list.Back()
		ent := elem.Value.(*entry)
		c.list.Remove(elem)
		delete(c.items, ent.key)
		c.usage -= ent.size
	}
}

// Capacity returns the max cache size in bytes.
func (c *LRUCache) Capacity() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.capacity
}

// Usage returns the current cache usage in bytes.
func (c *LRUCache) Usage() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.usage
}

// Stats returns the number of hits and misses.
func (c *LRUCache) Stats() (uint64, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses
}

