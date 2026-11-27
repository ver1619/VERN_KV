// Reduce folds a core.Iterator[T] into a single accumulated value.
package ops

import "github.com/ver1619/VERN_KV/iter/core"

// Reduce consumes an iterator and folds all elements into a single result using fn.
func Reduce[T any, R any](it core.Iterator[T], init R, fn func(R, T) R) R {
	acc := init

	for {
		val, ok := it.Next()
		if !ok {
			break
		}
		acc = fn(acc, val)
	}

	return acc
}
