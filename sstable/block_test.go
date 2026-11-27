package sstable

import (
	"bytes"
	"fmt"
	"testing"
	"github.com/ver1619/VERN_KV/internal"
)

func TestBlockBuilder(t *testing.T) {
	b := NewBlockBuilder()

	key1 := internal.EncodeInternalKey([]byte("key1"), 1, internal.RecordTypeValue)
	key2 := internal.EncodeInternalKey([]byte("key2"), 2, internal.RecordTypeValue)
	key3 := internal.EncodeInternalKey([]byte("key3"), 3, internal.RecordTypeValue)

	b.Add(key1, []byte("val1"))
	b.Add(key2, []byte("val2"))
	b.Add(key3, []byte("val3"))

	content := b.Finish()

	it := NewBlockIterator(content)

	it.SeekToFirst()
	if !it.Valid() {
		t.Fatalf("Iterator should be valid on first element")
	}
	if !bytes.Equal(it.Key(), key1) {
		t.Errorf("Expected key1, got %s", it.Key())
	}
	if string(it.Value()) != "val1" {
		t.Errorf("Expected val1, got %s", it.Value())
	}

	// Test Next
	it.Next()
	if !it.Valid() {
		t.Fatalf("Iterator invalid after Next")
	}
	if !bytes.Equal(it.Key(), key2) {
		t.Errorf("Expected key2, got %s", it.Key())
	}

	it.Next()
	if !bytes.Equal(it.Key(), key3) {
		t.Errorf("Expected key3, got %s", it.Key())
	}

	it.Next()
	if it.Valid() {
		t.Errorf("Iterator should be invalid after last element")
	}
}

func TestBlockSeek(t *testing.T) {
	b := NewBlockBuilder()

	// Trigger multiple restart points.
	for i := 0; i < 100; i++ {
		key := []byte(fmt.Sprintf("key%03d", i))
		ikey := internal.EncodeInternalKey(key, 10, internal.RecordTypeValue)
		b.Add(ikey, []byte("val"))
	}

	content := b.Finish()
	it := NewBlockIterator(content)

	tests := []struct {
		target string
		want   string
	}{
		{"key000", "key000"},
		{"key050", "key050"},
		{"key099", "key099"},
		{"key010", "key010"},
		{"key00", "key000"},   // Seek before first
		{"key049a", "key050"}, // Seek between keys
	}

	for _, tt := range tests {
		lookupKey := internal.EncodeInternalKey([]byte(tt.target), ^uint64(0)>>8, internal.RecordTypeValue)
		it.Seek(lookupKey)
		if !it.Valid() {
			t.Errorf("Seek(%s) returned invalid iterator", tt.target)
			continue
		}
		userKey := internal.ExtractUserKey(it.Key())
		if string(userKey) != tt.want {
			t.Errorf("Seek(%s) want %s, got %s", tt.target, tt.want, userKey)
		}
	}

	// Seek past end
	lookupKey := internal.EncodeInternalKey([]byte("key999"), ^uint64(0)>>8, internal.RecordTypeValue)
	it.Seek(lookupKey)
	if it.Valid() {
		t.Errorf("Seek past end should be invalid")
	}
}
