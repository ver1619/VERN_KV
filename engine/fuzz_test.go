package engine

import (
	"bytes"
	"testing"
	"github.com/ver1619/VERN_KV/wal"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 10: Fuzz Testing
// ──────────────────────────────────────────────────────────────────────────────

// FuzzPutGet uses Go's native fuzzing engine to generate random key and value byte slices.
func FuzzPutGet(f *testing.F) {
	// Seed corpus
	f.Add([]byte("key1"), []byte("value1"))
	f.Add([]byte("user:1001"), []byte("alice@example.com"))
	f.Add([]byte("binary_\x00\xFF\xfe"), []byte("\x00\x01\x02\x03\xFF"))

	dir := f.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		f.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	f.Fuzz(func(t *testing.T, key []byte, val []byte) {
		if len(key) == 0 || len(key) > opts.MaxKeySize || len(val) > opts.MaxValueSize {
			// Skip invalid inputs that exceed configured boundaries
			return
		}

		// Put key
		if err := db.Put(key, val); err != nil {
			t.Fatalf("Put failed for key %q: %v", key, err)
		}

		// Get key
		got, err := db.Get(key)
		if err != nil {
			t.Fatalf("Get failed for key %q: %v", key, err)
		}

		if !bytes.Equal(got, val) {
			t.Fatalf("Fuzz mismatch for key %q: got %v, want %v", key, got, val)
		}
	})
}

// FuzzBatchOperations fuzzes batch payloads with random keys, values, and op types.
func FuzzBatchOperations(f *testing.F) {
	f.Add([]byte("k1"), []byte("v1"), uint8(1))
	f.Add([]byte("k2"), []byte(""), uint8(2))

	dir := f.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		f.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	f.Fuzz(func(t *testing.T, key []byte, val []byte, opType uint8) {
		if len(key) == 0 || len(key) > opts.MaxKeySize || len(val) > opts.MaxValueSize {
			return
		}

		op := wal.LogicalTypePut
		if opType%2 == 0 {
			op = wal.LogicalTypeDelete
		}

		batch := &wal.Batch{
			Records: []wal.LogicalRecord{
				{Key: key, Value: val, Type: op},
			},
		}

		// Write batch
		if err := db.Write(batch); err != nil {
			t.Fatalf("Write batch failed: %v", err)
		}

		// Verify GET behavior matches OP type
		if op == wal.LogicalTypePut {
			got, err := db.Get(key)
			if err != nil || !bytes.Equal(got, val) {
				t.Fatalf("Batch PUT check failed for %q: %v, got %v", key, err, got)
			}
		} else {
			_, err := db.Get(key)
			if err != ErrNotFound {
				t.Fatalf("Batch DELETE check expected ErrNotFound for %q, got %v", key, err)
			}
		}
	})
}
