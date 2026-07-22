package stream

import "vernkv/iter/ops"

// Filter returns a new Stream with only elements satisfying pred.
func (s Stream[T]) Filter(pred func(T) bool) Stream[T] {
	return Stream[T]{it: ops.Filter(s.it, pred)}
}
