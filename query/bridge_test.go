package query

import (
	"reflect"
	"testing"
)

// mockEngineIterator implements engine.Iterator for testing
type mockEngineIterator struct {
	keys   [][]byte
	values [][]byte
	idx    int
	valid  bool
}

func newMockIterator(k, v []string) *mockEngineIterator {
	keys := make([][]byte, len(k))
	values := make([][]byte, len(v))
	for i, key := range k {
		keys[i] = []byte(key)
		values[i] = []byte(v[i])
	}
	return &mockEngineIterator{keys: keys, values: values}
}

func (m *mockEngineIterator) SeekToFirst() {
	if len(m.keys) > 0 {
		m.idx = 0
		m.valid = true
	} else {
		m.valid = false
	}
}

func (m *mockEngineIterator) Next() {
	if m.valid {
		m.idx++
		if m.idx >= len(m.keys) {
			m.valid = false
		}
	}
}

func (m *mockEngineIterator) Valid() bool {
	return m.valid
}

func (m *mockEngineIterator) Key() []byte {
	if !m.valid {
		return nil
	}
	return m.keys[m.idx]
}

func (m *mockEngineIterator) Value() []byte {
	if !m.valid {
		return nil
	}
	return m.values[m.idx]
}

func TestIteratorBridge(t *testing.T) {
	mock := newMockIterator(
		[]string{"a", "b", "c"},
		[]string{"1", "2", "3"},
	)

	bridge := Bridge(mock)

	expected := []KV{
		{Key: []byte("a"), Value: []byte("1")},
		{Key: []byte("b"), Value: []byte("2")},
		{Key: []byte("c"), Value: []byte("3")},
	}

	var results []KV
	for {
		kv, ok := bridge.Next()
		if !ok {
			break
		}
		results = append(results, kv)
	}

	if len(results) != len(expected) {
		t.Fatalf("expected %d results, got %d", len(expected), len(results))
	}

	for i := range results {
		if !reflect.DeepEqual(results[i].Key, expected[i].Key) {
			t.Errorf("expected key %s, got %s", expected[i].Key, results[i].Key)
		}
		if !reflect.DeepEqual(results[i].Value, expected[i].Value) {
			t.Errorf("expected val %s, got %s", expected[i].Value, results[i].Value)
		}
	}
}

func TestIteratorBridgeEmpty(t *testing.T) {
	mock := newMockIterator(nil, nil)
	bridge := Bridge(mock)

	_, ok := bridge.Next()
	if ok {
		t.Fatalf("expected empty iterator to return false")
	}
}
