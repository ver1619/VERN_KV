package engine

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/ver1619/VERN_KV/wal"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 5: PUT / GET / DELETE (Engine Core) Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestPutGetBasic performs 10,000 sequential PUT operations followed by GET queries.
func TestPutGetBasic(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	n := 10_000
	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("key-%06d", i))
		v := []byte(fmt.Sprintf("val-%06d", i))
		if err := db.Put(k, v); err != nil {
			t.Fatalf("Put at %d failed: %v", i, err)
		}
	}

	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("key-%06d", i))
		expected := fmt.Sprintf("val-%06d", i)
		got, err := db.Get(k)
		if err != nil {
			t.Fatalf("Get at %d failed: %v", i, err)
		}
		if string(got) != expected {
			t.Fatalf("Get at %d mismatch: expected %s, got %s", i, expected, got)
		}
	}
}

// TestPutOverwrite overwrites the same key 1,000 times with different values.
func TestPutOverwrite(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	k := []byte("overwrite-key")
	n := 1000

	for i := 0; i < n; i++ {
		v := []byte(fmt.Sprintf("ver-%d", i))
		if err := db.Put(k, v); err != nil {
			t.Fatalf("Put at iteration %d: %v", i, err)
		}
	}

	got, err := db.Get(k)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	expected := fmt.Sprintf("ver-%d", n-1)
	if string(got) != expected {
		t.Fatalf("expected %s, got %s", expected, got)
	}
}

// TestDeleteAndGet verifies that deleting a key returns ErrNotFound on subsequent Get.
func TestDeleteAndGet(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	k := []byte("del-test")
	v := []byte("data")

	db.Put(k, v)
	val, err := db.Get(k)
	if err != nil || string(val) != "data" {
		t.Fatalf("initial get failed: %v, %s", err, val)
	}

	if err := db.Delete(k); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err = db.Get(k)
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

// TestDeleteNonExistent deletes a key that was never inserted.
func TestDeleteNonExistent(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Deleting non-existent key should succeed without error.
	if err := db.Delete([]byte("never-existed")); err != nil {
		t.Fatalf("Delete non-existent key failed: %v", err)
	}

	_, err = db.Get([]byte("never-existed"))
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// TestPutEmptyValue verifies storing and retrieving empty (0-byte) values.
func TestPutEmptyValue(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	k := []byte("empty-val-key")
	if err := db.Put(k, []byte{}); err != nil {
		t.Fatalf("Put empty value failed: %v", err)
	}

	got, err := db.Get(k)
	if err != nil {
		t.Fatalf("Get empty value failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 bytes value, got %d bytes", len(got))
	}
}

// TestPutMaxPayload tests PUT operations at payload limits.
func TestPutMaxPayload(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.MaxKeySize = 64
	opts.MaxValueSize = 1024

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Exact max sizes
	maxKey := bytes.Repeat([]byte("k"), 64)
	maxVal := bytes.Repeat([]byte("v"), 1024)

	if err := db.Put(maxKey, maxVal); err != nil {
		t.Fatalf("Put at exact max payload failed: %v", err)
	}

	got, err := db.Get(maxKey)
	if err != nil {
		t.Fatalf("Get at exact max payload failed: %v", err)
	}
	if !bytes.Equal(got, maxVal) {
		t.Fatal("retrieved max payload does not match original")
	}
}

// TestPutExceedPayload tests that exceeding MaxKeySize or MaxValueSize returns ErrPayloadTooLarge.
func TestPutExceedPayload(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.MaxKeySize = 32
	opts.MaxValueSize = 64

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Key too large
	bigKey := bytes.Repeat([]byte("k"), 33)
	if err := db.Put(bigKey, []byte("val")); err != ErrPayloadTooLarge {
		t.Fatalf("expected ErrPayloadTooLarge for key, got %v", err)
	}

	// Value too large
	bigVal := bytes.Repeat([]byte("v"), 65)
	if err := db.Put([]byte("key"), bigVal); err != ErrPayloadTooLarge {
		t.Fatalf("expected ErrPayloadTooLarge for val, got %v", err)
	}
}

// TestGetAfterFlush tests writing to memtable, flushing to SSTable, and querying.
func TestGetAfterFlush(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	n := 1000
	for i := 0; i < n; i++ {
		db.Put([]byte(fmt.Sprintf("flush-%04d", i)), []byte(fmt.Sprintf("v-%04d", i)))
	}

	// Trigger flush
	db.freezeMemtable()
	time.Sleep(100 * time.Millisecond) // Allow flush worker to complete

	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("flush-%04d", i))
		expected := fmt.Sprintf("v-%04d", i)
		got, err := db.Get(k)
		if err != nil {
			t.Fatalf("Get after flush failed at %d: %v", i, err)
		}
		if string(got) != expected {
			t.Fatalf("Get after flush mismatch at %d: expected %s, got %s", i, expected, got)
		}
	}
}

// TestGetAfterCompaction tests writing, flushing multiple tables, compacting, and reading back.
func TestGetAfterCompaction(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Write batch 1 & flush
	for i := 0; i < 500; i++ {
		db.Put([]byte(fmt.Sprintf("c-key-%04d", i)), []byte("val1"))
	}
	db.freezeMemtable()
	time.Sleep(100 * time.Millisecond)

	// Write batch 2 & flush
	for i := 250; i < 750; i++ {
		db.Put([]byte(fmt.Sprintf("c-key-%04d", i)), []byte("val2"))
	}
	db.freezeMemtable()
	time.Sleep(100 * time.Millisecond)

	// Compact level 0
	db.CompactLevel(0)

	// Verify values after compaction: 0..249 = val1, 250..749 = val2
	for i := 0; i < 750; i++ {
		k := []byte(fmt.Sprintf("c-key-%04d", i))
		got, err := db.Get(k)
		if err != nil {
			t.Fatalf("Get after compaction failed at %d: %v", i, err)
		}
		expected := "val1"
		if i >= 250 {
			expected = "val2"
		}
		if string(got) != expected {
			t.Fatalf("Get after compaction mismatch at %d: expected %s, got %s", i, expected, got)
		}
	}
}

// TestBatchPutGet tests applying atomic write batches.
func TestBatchPutGet(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	batch := &wal.Batch{
		Records: []wal.LogicalRecord{
			{Key: []byte("bk1"), Value: []byte("bv1"), Type: wal.LogicalTypePut},
			{Key: []byte("bk2"), Value: []byte("bv2"), Type: wal.LogicalTypePut},
			{Key: []byte("bk3"), Value: []byte("bv3"), Type: wal.LogicalTypePut},
		},
	}

	if err := db.Write(batch); err != nil {
		t.Fatalf("Write batch failed: %v", err)
	}

	for i := 1; i <= 3; i++ {
		k := []byte(fmt.Sprintf("bk%d", i))
		expected := fmt.Sprintf("bv%d", i)
		got, err := db.Get(k)
		if err != nil || string(got) != expected {
			t.Fatalf("Get batch key %s failed: %v, got %s", k, err, got)
		}
	}
}

// TestBatchMixed tests batches containing interleaved PUTs and DELETEs.
func TestBatchMixed(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("target_del"), []byte("initial"))

	batch := &wal.Batch{
		Records: []wal.LogicalRecord{
			{Key: []byte("new_put"), Value: []byte("new_val"), Type: wal.LogicalTypePut},
			{Key: []byte("target_del"), Value: nil, Type: wal.LogicalTypeDelete},
		},
	}

	if err := db.Write(batch); err != nil {
		t.Fatalf("Write mixed batch failed: %v", err)
	}

	// Verify new_put exists
	v, err := db.Get([]byte("new_put"))
	if err != nil || string(v) != "new_val" {
		t.Fatalf("new_put check failed: %v, %s", err, v)
	}

	// Verify target_del returns ErrNotFound
	_, err = db.Get([]byte("target_del"))
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound for target_del, got %v", err)
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkPutGetMixed(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	n := 50_000
	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("key-%08d", i))
		v := []byte("payload-value-bench")
		db.Put(k, v)
	}

	rng := rand.New(rand.NewSource(42))

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := rng.Intn(n)
		k := []byte(fmt.Sprintf("key-%08d", idx))

		if i%2 == 0 {
			// 50% Read
			db.Get(k)
		} else {
			// 50% Write
			v := []byte(fmt.Sprintf("updated-payload-%d", i))
			db.Put(k, v)
		}
	}
}
