// Collect consumes a core.Iterator[T] into a materialized Go slice.
package ops

import "github.com/ver1619/VERN_KV/iter/core"

// Collect consumes an iterator and returns all elements as a slice.
// If the iterator implements core.SizedIterator, the slice is pre-allocated.
func Collect[T any](it core.Iterator[T]) []T {
	result := []T{}

	if sized, ok := it.(core.SizedIterator); ok {
		if n := sized.Len(); n > 0 {
			result = make([]T, 0, n)
		}
	}

	for {
		val, ok := it.Next()
		if !ok {
			break
		}
		result = append(result, val)
	}

	return result
}
