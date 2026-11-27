// User-facing merged iterator translating internal sequence-ordered keys, tombstones, snapshots, and TTL expirations.
package engine

import (
	"github.com/ver1619/VERN_KV/internal"
	"github.com/ver1619/VERN_KV/iterators"
)

// Iterator is a user-facing iterator.
type Iterator interface {
	SeekToFirst()
	Seek(key []byte)
	Next()
	Valid() bool
	Key() []byte
	Value() []byte
	Close() error
}

type dbIterator struct {
	inner   iterators.InternalIterator
	closers []func() error
}

func (it *dbIterator) Close() error {
	var firstErr error
	for _, closeFn := range it.closers {
		if err := closeFn(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	it.closers = nil
	return firstErr
}

func (it *dbIterator) SeekToFirst() {
	it.inner.SeekToFirst()
	it.skipTombstonesAndExpired()
}

func (it *dbIterator) Seek(key []byte) {
	lookupKey := internal.EncodeInternalKey(key, ^uint64(0)>>8, internal.RecordTypeValue)
	it.inner.Seek(lookupKey)
	it.skipTombstonesAndExpired()
}

func (it *dbIterator) Next() {
	it.inner.Next()
	it.skipTombstonesAndExpired()
}

func (it *dbIterator) skipTombstonesAndExpired() {
	for it.inner.Valid() {
		_, typ, _ := internal.ExtractTrailer(it.inner.Key())
		if typ == internal.RecordTypeTombstone {
			it.inner.Next()
			continue
		}
		
		if typ == internal.RecordTypeTTLValue {
			_, expired := CheckTTL(typ, it.inner.Value())
			if expired {
				it.inner.Next()
				continue
			}
		}
		break
	}
}

func (it *dbIterator) Valid() bool {
	return it.inner.Valid()
}

// Key returns user key.
func (it *dbIterator) Key() []byte {
	return internal.ExtractUserKey(it.inner.Key())
}

// Value returns the associated value.
func (it *dbIterator) Value() []byte {
	_, typ, _ := internal.ExtractTrailer(it.inner.Key())
	val, _ := CheckTTL(typ, it.inner.Value())
	return val
}
