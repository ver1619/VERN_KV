// Thread-safe in-memory write buffer backed by an ordered SkipList and byte-size accounting.
package memtable

import (
	"bytes"
	"sync"
)

// Memtable represents an in-memory storage engine table supporting lock-free reads.
type Memtable struct {
	mu       sync.Mutex
	skiplist *Skiplist
}

// Entry represents a key-value pair.
type Entry struct {
	Key   []byte
	Value []byte
}

// RLock is kept for API compatibility. Lock-free reads do not require locking.
func (m *Memtable) RLock() {}

// RUnlock is kept for API compatibility. Lock-free reads do not require locking.
func (m *Memtable) RUnlock() {}

// New creates a fresh Memtable.
func New() *Memtable {
	return &Memtable{
		skiplist: NewSkiplist(),
	}
}

// Insert adds or updates a key-value pair (writer lock protected).
func (m *Memtable) Insert(key []byte, value []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.skiplist.Insert(key, value)
}

// Get looks up a key using a lock-free fast path.
func (m *Memtable) Get(key []byte) ([]byte, bool) {
	// 100% Lock-free read fast path
	it := m.skiplist.NewIterator()
	it.Seek(key)
	if it.Valid() && bytes.Equal(it.Key(), key) {
		return it.Value(), true
	}
	return nil, false
}

// Size returns the number of entries (lock-free).
func (m *Memtable) Size() int {
	return m.skiplist.Size()
}

// ApproximateSize returns estimated memory usage (lock-free).
func (m *Memtable) ApproximateSize() int {
	return m.skiplist.ApproximateSize()
}

// Iterator returns an iterator over the memtable (lock-free iteration).
func (m *Memtable) Iterator() *Iterator {
	return m.skiplist.NewIterator()
}
