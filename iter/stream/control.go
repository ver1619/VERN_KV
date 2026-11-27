// Fluent Stream control combinators (Take, Skip, TakeWhile, DropWhile) delegating to iter/ops.
package stream

import "github.com/ver1619/VERN_KV/iter/ops"

// Take returns a new Stream that yields at most n elements.
func (s Stream[T]) Take(n int) Stream[T] {
	return Stream[T]{it: ops.Take(s.it, n)}
}

// Skip returns a new Stream that discards the first n elements.
func (s Stream[T]) Skip(n int) Stream[T] {
	return Stream[T]{it: ops.Skip(s.it, n)}
}

// TakeWhile returns a new Stream that yields elements while pred is satisfied.
func (s Stream[T]) TakeWhile(pred func(T) bool) Stream[T] {
	return Stream[T]{it: ops.TakeWhile(s.it, pred)}
}

// DropWhile returns a new Stream that skips elements while pred is satisfied, then yields the rest.
func (s Stream[T]) DropWhile(pred func(T) bool) Stream[T] {
	return Stream[T]{it: ops.DropWhile(s.it, pred)}
}

// ForEach consumes the stream and applies fn to each element.
func (s Stream[T]) ForEach(fn func(T)) {
	ops.ForEach(s.it, fn)
}
