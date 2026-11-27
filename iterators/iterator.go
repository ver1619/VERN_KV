// Defines the InternalIterator cursor interface shared across memtables, SSTables, and merge streams.
package iterators

// InternalIterator interface.
type InternalIterator interface {
	SeekToFirst()
	Seek(key []byte)
	Next()
	Valid() bool
	Key() []byte
	Value() []byte
}
