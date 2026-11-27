package sstable

import (
	"fmt"
	"path/filepath"
	"testing"
	"github.com/ver1619/VERN_KV/internal"
)

func TestFullSSTable(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.sst")

	// Build SSTable
	b, err := NewBuilder(file)
	if err != nil {
		t.Fatalf("NewBuilder: %v", err)
	}

	// Write data spanning multiple blocks.
	const numKeys = 1000
	for i := 0; i < numKeys; i++ {
		key := fmt.Sprintf("k%04d", i)
		value := fmt.Sprintf("v%04d", i)
		ikey := internal.EncodeInternalKey([]byte(key), 10, internal.RecordTypeValue)
		// Each entry is approximately 25 bytes.
		if err := b.Add(ikey, []byte(value)); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Read SSTable
	r, err := NewReader(file, nil)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	defer r.Close()

	it, err := r.NewIterator()
	if err != nil {
		t.Fatalf("NewIterator: %v", err)
	}

	// Verify Scan
	it.SeekToFirst()
	count := 0
	for it.Valid() {
		userKey := internal.ExtractUserKey(it.Key())
		want := fmt.Sprintf("k%04d", count)
		if string(userKey) != want {
			t.Errorf("Scan mismatch at %d: want %s, got %s", count, want, userKey)
		}
		count++
		it.Next()
	}

	if count != numKeys {
		t.Errorf("Expected %d keys, got %d", numKeys, count)
	}

	// Verify Seek
	seekTests := []struct {
		target string
		want   string
	}{
		{"k0000", "k0000"},
		{"k0500", "k0500"},
		{"k0999", "k0999"},
		{"k0100", "k0100"},
		{"k0100a", "k0101"},
	}

	for _, tt := range seekTests {
		lookupKey := internal.EncodeInternalKey([]byte(tt.target), ^uint64(0)>>8, internal.RecordTypeValue)
		it.Seek(lookupKey)
		if !it.Valid() {
			t.Errorf("Seek(%s) invalid", tt.target)
			continue
		}
		userKey := internal.ExtractUserKey(it.Key())
		if string(userKey) != tt.want {
			t.Errorf("Seek(%s) want %s, got %s", tt.target, tt.want, userKey)
		}
	}
}
