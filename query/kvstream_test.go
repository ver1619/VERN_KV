package query

import (
	"testing"
)

func TestKVStream(t *testing.T) {
	mock := newMockIterator(
		[]string{"a", "b", "c", "d"},
		[]string{"1", "2", "3", "4"},
	)

	stream, _ := FromIterator(mock, nil)
	results := stream.Collect()

	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
}

func TestKVStreamWhereKey(t *testing.T) {
	mock := newMockIterator(
		[]string{"user:1", "user:2", "org:1"},
		[]string{"Alice", "Bob", "Acme"},
	)

	stream, _ := FromIterator(mock, nil)
	results := stream.WhereKey(func(k []byte) bool {
		return string(k[:5]) == "user:"
	}).Collect()

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if string(results[0].Key) != "user:1" {
		t.Errorf("expected user:1, got %s", string(results[0].Key))
	}
}

func TestKVStreamWhereValue(t *testing.T) {
	mock := newMockIterator(
		[]string{"1", "2", "3"},
		[]string{"Alice", "Bob", "Charlie"},
	)

	stream, _ := FromIterator(mock, nil)
	results := stream.WhereValue(func(v []byte) bool {
		return len(v) > 3
	}).Collect()

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
}

func TestKVStreamLimitOffset(t *testing.T) {
	mock := newMockIterator(
		[]string{"1", "2", "3", "4", "5"},
		[]string{"a", "b", "c", "d", "e"},
	)

	stream, _ := FromIterator(mock, nil)
	results := stream.Offset(1).Limit(2).Collect()

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if string(results[0].Value) != "b" || string(results[1].Value) != "c" {
		t.Errorf("unexpected results: %v", results)
	}
}

func TestKVStreamCollectKeysValues(t *testing.T) {
	mock := newMockIterator(
		[]string{"1", "2", "3"},
		[]string{"a", "b", "c"},
	)

	// Since CollectKeys consumes the stream, we recreate it to test values
	s, _ := FromIterator(mock, nil)
	keys := s.CollectKeys()
	if len(keys) != 3 || string(keys[0]) != "1" {
		t.Errorf("unexpected keys: %v", keys)
	}

	mock2 := newMockIterator(
		[]string{"1", "2", "3"},
		[]string{"a", "b", "c"},
	)
	s2, _ := FromIterator(mock2, nil)
	vals := s2.CollectValues()
	if len(vals) != 3 || string(vals[0]) != "a" {
		t.Errorf("unexpected vals: %v", vals)
	}
}

func TestKVStreamMap(t *testing.T) {
	mock := newMockIterator(
		[]string{"1"},
		[]string{"a"},
	)

	s, _ := FromIterator(mock, nil)
	results := s.Map(func(kv KV) KV {
		return KV{Key: kv.Key, Value: append(kv.Value, 'x')}
	}).Collect()

	if string(results[0].Value) != "ax" {
		t.Errorf("unexpected map result: %s", results[0].Value)
	}
}

func TestStreamDrainer(t *testing.T) {
	mock := newMockIterator(
		[]string{"1", "2"},
		[]string{"a", "b"},
	)

	stream, _ := FromIterator(mock, nil)
	it := stream.Iterator() // gets core iterator through drainer

	kv1, ok1 := it.Next()
	if !ok1 || string(kv1.Key) != "1" {
		t.Errorf("expected 1, got %v", kv1)
	}

	kv2, ok2 := it.Next()
	if !ok2 || string(kv2.Key) != "2" {
		t.Errorf("expected 2, got %v", kv2)
	}

	_, ok3 := it.Next()
	if ok3 {
		t.Errorf("expected false")
	}
}
