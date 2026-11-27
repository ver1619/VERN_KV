// Adapter bridging the storage engine's cursor-based iterators to vernkv/iter's core.Iterator[KV] pull interface.
package query

// CursorIterator is an interface that matches the engine's cursor-style iterators.
// Defined here to avoid import cycles with the engine package.
type CursorIterator interface {
	SeekToFirst()
	Next()
	Valid() bool
	Key() []byte
	Value() []byte
}

// IteratorBridge adapts CursorIterator (cursor-style: SeekToFirst/Next/Valid/Key/Value)
// to core.Iterator[KV] (pull-based: Next() (KV, bool)).
//
// This is the critical integration point between the storage engine and the itFrame
// iterator framework. The engine's internal cursor-style iterators are necessary for
// merge and compaction operations, but the pull-based model is cleaner for user queries.
type IteratorBridge struct {
	inner   CursorIterator
	started bool
	done    bool
}

// Bridge creates a pull-based iterator from an engine cursor iterator.
func Bridge(it CursorIterator) *IteratorBridge {
	return &IteratorBridge{inner: it}
}

// Close closes the underlying iterator if it implements Close() error.
func (b *IteratorBridge) Close() error {
	if b.inner == nil {
		return nil
	}
	if closer, ok := b.inner.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

// Next returns the next key-value pair, or (zero, false) when exhausted.
// On the first call, it seeks to the first entry. Subsequent calls advance the cursor.
// Key and value bytes are copied to avoid referencing internal engine buffers.
func (b *IteratorBridge) Next() (KV, bool) {
	if b.done || b.inner == nil {
		return KV{}, false
	}
	if !b.started {
		b.inner.SeekToFirst()
		b.started = true
	} else {
		b.inner.Next()
	}

	if !b.inner.Valid() {
		b.done = true
		_ = b.Close()
		return KV{}, false
	}

	// Copy key and value to decouple from internal buffer lifecycle.
	key := make([]byte, len(b.inner.Key()))
	copy(key, b.inner.Key())

	val := make([]byte, len(b.inner.Value()))
	copy(val, b.inner.Value())

	return KV{Key: key, Value: val}, true
}
