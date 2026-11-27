// Package query bridges the storage engine's cursor iterators with the vernkv/iter
// stream pipeline so callers can filter, map, and aggregate key-value pairs cleanly.
package query

// KV represents a key-value pair yielded by database iterators.
type KV struct {
	Key   []byte
	Value []byte
}
