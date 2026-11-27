// Bounded LRU cache of open SSTable Reader handles preventing repeated file-open overhead on hot point/range reads.
package engine

import (
	"container/list"
	"sync"

	"github.com/ver1619/VERN_KV/internal/cache"
	"github.com/ver1619/VERN_KV/sstable"
)

const defaultTableCacheCapacity = 128

// tableCache caches open *sstable.Reader instances (including loaded Bloom filters)
// with reference counting so readers can be shared safely across concurrent lookups
// and closed promptly upon eviction or compaction.
type tableCache struct {
	mu         sync.Mutex
	capacity   int
	blockCache cache.Cache
	entries    map[uint64]*list.Element
	lru        *list.List
}

type tableCacheEntry struct {
	fileNum uint64
	reader  *sstable.Reader
	refs    int32
	evicted bool
}

func newTableCache(capacity int, blockCache cache.Cache) *tableCache {
	if capacity <= 0 {
		capacity = defaultTableCacheCapacity
	}
	return &tableCache{
		capacity:   capacity,
		blockCache: blockCache,
		entries:    make(map[uint64]*list.Element),
		lru:        list.New(),
	}
}

// Acquire returns a cached *sstable.Reader for fileNum along with a release callback.
func (tc *tableCache) Acquire(fileNum uint64, path string) (*sstable.Reader, func(), error) {
	tc.mu.Lock()
	if elem, ok := tc.entries[fileNum]; ok {
		ent := elem.Value.(*tableCacheEntry)
		ent.refs++
		tc.lru.MoveToFront(elem)
		tc.mu.Unlock()
		return ent.reader, func() { tc.release(ent) }, nil
	}
	tc.mu.Unlock()

	reader, err := sstable.NewReader(path, tc.blockCache)
	if err != nil {
		return nil, nil, err
	}

	tc.mu.Lock()
	// Check if another goroutine raced to insert the same fileNum.
	if elem, ok := tc.entries[fileNum]; ok {
		ent := elem.Value.(*tableCacheEntry)
		ent.refs++
		tc.lru.MoveToFront(elem)
		tc.mu.Unlock()
		_ = reader.Close()
		return ent.reader, func() { tc.release(ent) }, nil
	}

	ent := &tableCacheEntry{
		fileNum: fileNum,
		reader:  reader,
		refs:    1,
	}
	elem := tc.lru.PushFront(ent)
	tc.entries[fileNum] = elem
	tc.evictOverflowLocked()
	tc.mu.Unlock()

	return reader, func() { tc.release(ent) }, nil
}

func (tc *tableCache) release(ent *tableCacheEntry) {
	tc.mu.Lock()
	ent.refs--
	shouldClose := ent.evicted && ent.refs == 0
	tc.mu.Unlock()

	if shouldClose {
		_ = ent.reader.Close()
	}
}

func (tc *tableCache) evictOverflowLocked() {
	for len(tc.entries) > tc.capacity {
		back := tc.lru.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*tableCacheEntry)
		tc.lru.Remove(back)
		delete(tc.entries, ent.fileNum)
		ent.evicted = true
		if ent.refs == 0 {
			_ = ent.reader.Close()
		}
	}
}

// Evict removes fileNum from the cache and closes its reader once all references drop.
func (tc *tableCache) Evict(fileNum uint64) {
	tc.mu.Lock()
	elem, ok := tc.entries[fileNum]
	if !ok {
		tc.mu.Unlock()
		return
	}
	ent := elem.Value.(*tableCacheEntry)
	tc.lru.Remove(elem)
	delete(tc.entries, fileNum)
	ent.evicted = true
	shouldClose := ent.refs == 0
	tc.mu.Unlock()

	if shouldClose {
		_ = ent.reader.Close()
	}
}

// CloseAll evicts and closes all cached readers.
func (tc *tableCache) CloseAll() {
	tc.mu.Lock()
	var toClose []*sstable.Reader
	for fileNum, elem := range tc.entries {
		ent := elem.Value.(*tableCacheEntry)
		ent.evicted = true
		if ent.refs == 0 {
			toClose = append(toClose, ent.reader)
		}
		delete(tc.entries, fileNum)
	}
	tc.lru.Init()
	tc.mu.Unlock()

	for _, r := range toClose {
		_ = r.Close()
	}
}
