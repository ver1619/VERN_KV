// Implements KVStream, a fluent wrapper over vernkv/iter/stream for range, prefix, and full-DB scans.
package query

import (
	"github.com/ver1619/VERN_KV/iter/core"
	"github.com/ver1619/VERN_KV/iter/ops"
	"github.com/ver1619/VERN_KV/iter/stream"
)

// KVStream is a fluent, chainable query over key-value pairs.
// It wraps vernkv/iter's Stream[KV] and adds KV-specific convenience methods.
type KVStream struct {
	inner stream.Stream[KV]
}

// FromIterator creates a KVStream from a CursorIterator.
func FromIterator(it CursorIterator, err error) (KVStream, error) {
	if err != nil {
		return KVStream{}, err
	}
	return KVStream{inner: stream.From[KV](Bridge(it))}, nil
}

// --- Delegate itFrame Stream methods ---

// Filter returns a new KVStream that only yields pairs satisfying pred.
func (s KVStream) Filter(pred func(KV) bool) KVStream {
	return KVStream{inner: s.inner.Filter(pred)}
}

// Map transforms each KV pair using fn.
func (s KVStream) Map(fn func(KV) KV) KVStream {
	return KVStream{inner: s.inner.Map(fn)}
}

// Take returns a new KVStream that yields at most n pairs.
func (s KVStream) Take(n int) KVStream {
	return KVStream{inner: s.inner.Take(n)}
}

// Skip returns a new KVStream that discards the first n pairs.
func (s KVStream) Skip(n int) KVStream {
	return KVStream{inner: s.inner.Skip(n)}
}

// TakeWhile yields pairs while pred is satisfied.
func (s KVStream) TakeWhile(pred func(KV) bool) KVStream {
	return KVStream{inner: s.inner.TakeWhile(pred)}
}

// DropWhile skips pairs while pred is satisfied, then yields the rest.
func (s KVStream) DropWhile(pred func(KV) bool) KVStream {
	return KVStream{inner: s.inner.DropWhile(pred)}
}

// Collect consumes the stream and returns all pairs as a slice.
func (s KVStream) Collect() []KV {
	return s.inner.Collect()
}

// Count consumes the stream and returns the number of pairs.
func (s KVStream) Count() int {
	return s.inner.Count()
}

// Reduce folds all pairs into a single KV using fn.
func (s KVStream) Reduce(init KV, fn func(acc, val KV) KV) KV {
	return s.inner.Reduce(init, fn)
}

// ForEach consumes the stream and applies fn to each pair.
func (s KVStream) ForEach(fn func(KV)) {
	s.inner.ForEach(fn)
}

// Any returns true if at least one pair satisfies pred.
func (s KVStream) Any(pred func(KV) bool) bool {
	return s.inner.Any(pred)
}

// All returns true if every pair satisfies pred.
func (s KVStream) All(pred func(KV) bool) bool {
	return s.inner.All(pred)
}

// --- KV-Specific convenience methods ---

// WhereKey filters pairs where the key satisfies pred.
func (s KVStream) WhereKey(pred func([]byte) bool) KVStream {
	return s.Filter(func(kv KV) bool { return pred(kv.Key) })
}

// WhereValue filters pairs where the value satisfies pred.
func (s KVStream) WhereValue(pred func([]byte) bool) KVStream {
	return s.Filter(func(kv KV) bool { return pred(kv.Value) })
}

// Limit returns at most n pairs (alias for Take).
func (s KVStream) Limit(n int) KVStream {
	return s.Take(n)
}

// Offset skips the first n pairs (alias for Skip).
func (s KVStream) Offset(n int) KVStream {
	return s.Skip(n)
}

// Iterator returns the underlying core.Iterator[KV] for use with itFrame
// standalone operations (GroupBy, Join, Aggregate, MapTo, etc.).
func (s KVStream) Iterator() core.Iterator[KV] {
	return s.coreIterator()
}

// Keys extracts only the keys from a KV iterator.
func Keys(it core.Iterator[KV]) core.Iterator[[]byte] {
	return ops.Map(it, func(kv KV) []byte { return kv.Key })
}

// Values extracts only the values from a KV iterator.
func Values(it core.Iterator[KV]) core.Iterator[[]byte] {
	return ops.Map(it, func(kv KV) []byte { return kv.Value })
}

// CollectKeys consumes the stream and returns all keys as a slice.
func (s KVStream) CollectKeys() [][]byte {
	return ops.Collect(Keys(s.coreIterator()))
}

// CollectValues consumes the stream and returns all values as a slice.
func (s KVStream) CollectValues() [][]byte {
	return ops.Collect(Values(s.coreIterator()))
}

// coreIterator returns the underlying core.Iterator[KV] from the stream lazily.
func (s KVStream) coreIterator() core.Iterator[KV] {
	return s.inner.Iterator()
}
