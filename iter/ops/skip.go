// Skip lazily discards the first n elements yielded by a core.Iterator[T].
package ops

import "github.com/ver1619/VERN_KV/iter/core"

// SkipIterator skips the first n elements, then yields the rest.
type SkipIterator[T any] struct {
	it      core.Iterator[T]
	n       int
	skipped bool
	done    bool
}

// Skip creates a SkipIterator that discards the first n elements.
func Skip[T any](it core.Iterator[T], n int) core.Iterator[T] {
	return &SkipIterator[T]{it: it, n: n}
}

// Next returns the next element after skipping, or (zero, false) when exhausted.
func (s *SkipIterator[T]) Next() (T, bool) {
	if s.done {
		var zero T
		return zero, false
	}
	if !s.skipped {
		for i := 0; i < s.n; i++ {
			_, ok := s.it.Next()
			if !ok {
				s.skipped = true
				s.done = true
				var zero T
				return zero, false
			}
		}
		s.skipped = true
	}
	val, ok := s.it.Next()
	if !ok {
		s.done = true
	}
	return val, ok
}
