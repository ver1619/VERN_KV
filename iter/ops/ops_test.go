package ops

import "testing"

type countingIter[T any] struct {
	data  []T
	idx   int
	pulls int
}

func (c *countingIter[T]) Next() (T, bool) {
	c.pulls++
	if c.idx >= len(c.data) {
		var zero T
		return zero, false
	}
	v := c.data[c.idx]
	c.idx++
	return v, true
}

func TestSkipAndDropWhileCacheExhaustion(t *testing.T) {
	c1 := &countingIter[int]{data: []int{1}}
	sk := Skip[int](c1, 5)
	if _, ok := sk.Next(); ok {
		t.Fatal("expected Skip exhausted")
	}
	pullsBefore := c1.pulls
	if _, ok := sk.Next(); ok {
		t.Fatal("expected Skip still exhausted")
	}
	if c1.pulls != pullsBefore {
		t.Fatalf("Skip re-pulled exhausted iterator: %d -> %d", pullsBefore, c1.pulls)
	}

	c2 := &countingIter[int]{data: []int{1, 2}}
	dw := DropWhile[int](c2, func(v int) bool { return v < 10 })
	if _, ok := dw.Next(); ok {
		t.Fatal("expected DropWhile exhausted")
	}
	pullsBefore = c2.pulls
	if _, ok := dw.Next(); ok {
		t.Fatal("expected DropWhile still exhausted")
	}
	if c2.pulls != pullsBefore {
		t.Fatalf("DropWhile re-pulled exhausted iterator: %d -> %d", pullsBefore, c2.pulls)
	}
}

func TestFilterMapTakeWhileCollectCount(t *testing.T) {
	src := &countingIter[int]{data: []int{1, 2, 3, 4, 5}}
	it := TakeWhile[int](
		Map[int](
			Filter[int](src, func(v int) bool { return v > 1 }),
			func(v int) int { return v * 10 },
		),
		func(v int) bool { return v <= 40 },
	)
	got := Collect[int](it)
	want := []int{20, 30, 40}
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("at %d: expected %d, got %d", i, want[i], got[i])
		}
	}

	empty := Collect[int](&countingIter[int]{})
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", empty)
	}
	if cnt := Count[int](&countingIter[int]{data: []int{7, 8, 9}}); cnt != 3 {
		t.Fatalf("expected Count 3, got %d", cnt)
	}
}
