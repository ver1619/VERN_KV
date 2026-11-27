// Shared Cache interface used for SSTable data block caching.
package cache

// Cache interface.
type Cache interface {
	Get(key string) []byte
	Put(key string, value []byte)
	Stats() (hits, misses uint64)
}
