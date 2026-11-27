// Cursor adapter exposing an in-memory skip-list Memtable through InternalIterator.
package iterators

import "github.com/ver1619/VERN_KV/memtable"

// MemtableIterator provides an iterator interface for the memtable.
type MemtableIterator struct {
	iter *memtable.Iterator
	mt   *memtable.Memtable
}

func NewMemtableIterator(mt *memtable.Memtable) *MemtableIterator {
	return &MemtableIterator{
		iter: mt.Iterator(),
		mt:   mt,
	}
}

func (it *MemtableIterator) SeekToFirst() {
	it.mt.RLock()
	defer it.mt.RUnlock()
	it.iter.SeekToFirst()
}

func (it *MemtableIterator) Seek(key []byte) {
	it.mt.RLock()
	defer it.mt.RUnlock()
	it.iter.Seek(key)
}

func (it *MemtableIterator) Next() {
	it.mt.RLock()
	defer it.mt.RUnlock()
	it.iter.Next()
}

func (it *MemtableIterator) Valid() bool {
	it.mt.RLock()
	defer it.mt.RUnlock()
	return it.iter.Valid()
}

func (it *MemtableIterator) Key() []byte {
	it.mt.RLock()
	defer it.mt.RUnlock()
	return it.iter.Key()
}

func (it *MemtableIterator) Value() []byte {
	it.mt.RLock()
	defer it.mt.RUnlock()
	return it.iter.Value()
}
