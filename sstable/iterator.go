// Seek-capable SSTable table iterator scanning across index entries and cached/decompressed data blocks.
package sstable

import (
	"github.com/ver1619/VERN_KV/internal/cache"
)

// NewIterator creates table iterator.
func NewIterator(path string, cache cache.Cache) (*TableIterator, error) {

	r, err := NewReader(path, cache)
	if err != nil {
		return nil, err
	}

	return r.NewIterator()
}

// Close closes the underlying Reader file handle if owned by this iterator.
func (it *TableIterator) Close() error {
	if it.ownedReader && it.reader != nil {
		return it.reader.Close()
	}
	return nil
}
