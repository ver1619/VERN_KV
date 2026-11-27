package stream

import "testing"

type sliceIter[T any] struct {
	data []T
	idx  int
}

func (s *sliceIter[T]) Next() (T, bool) {
	if s.idx >= len(s.data) {
		var zero T
		return zero, false
	}
	v := s.data[s.idx]
	s.idx++
	return v, true
}

func TestStreamOperations(t *testing.T) {
	got := From[int](&sliceIter[int]{data: []int{1, 2, 3, 4, 5, 6, 7}}).
		Filter(func(v int) bool { return v%2 == 1 }).
		Map(func(v int) int { return v * 2 }).
		Skip(1).
		Take(2).
		Collect()

	want := []int{6, 10}
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("at %d: expected %d, got %d", i, want[i], got[i])
		}
	}

	s := From[int](&sliceIter[int]{data: []int{2, 4, 6}})
	if !s.All(func(v int) bool { return v%2 == 0 }) {
		t.Fatal("expected All even to be true")
	}

	s2 := From[int](&sliceIter[int]{data: []int{1, 2, 3}})
	if !s2.Any(func(v int) bool { return v == 2 }) {
		t.Fatal("expected Any == 2 to be true")
	}

	sum := From[int](&sliceIter[int]{data: []int{1, 2, 3, 4}}).Reduce(0, func(a, b int) int { return a + b })
	if sum != 10 {
		t.Fatalf("expected sum 10, got %d", sum)
	}
}
