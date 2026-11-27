package engine

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 7: TTL, Snapshots, Compaction Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestTTLExpiry verifies that keys written with a TTL expire after the duration elapsed.
func TestTTLExpiry(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Put with 200ms TTL
	key := []byte("short_lived")
	val := []byte("temp_val")
	if err := db.PutWithTTL(key, val, 200*time.Millisecond); err != nil {
		t.Fatalf("PutWithTTL failed: %v", err)
	}

	// Immediate Get should succeed
	got, err := db.Get(key)
	if err != nil || !bytes.Equal(got, val) {
		t.Fatalf("immediate Get failed: %v, got %s", err, got)
	}

	// Sleep 350ms to let TTL expire
	time.Sleep(350 * time.Millisecond)

	// Get after expiry should return ErrNotFound
	_, err = db.Get(key)
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after TTL expiry, got %v", err)
	}
}

// TestTTLNotExpired verifies that keys written with long TTL remain accessible.
func TestTTLNotExpired(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	key := []byte("long_lived")
	val := []byte("persistent_data")
	if err := db.PutWithTTL(key, val, 10*time.Minute); err != nil {
		t.Fatalf("PutWithTTL failed: %v", err)
	}

	got, err := db.Get(key)
	if err != nil || !bytes.Equal(got, val) {
		t.Fatalf("Get for long TTL failed: %v, got %s", err, got)
	}
}

// TestSnapshotIsolation verifies point-in-time read isolation across snapshots.
func TestSnapshotIsolation(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("snap_key"), []byte("val_v1"))

	// Take snapshot 1
	snap1 := db.GetSnapshot()

	// Update key
	db.Put([]byte("snap_key"), []byte("val_v2"))

	// Take snapshot 2
	snap2 := db.GetSnapshot()

	// Update key again
	db.Put([]byte("snap_key"), []byte("val_v3"))

	// Read via snap1 -> val_v1
	v1, err := db.GetWithOptions([]byte("snap_key"), &ReadOptions{Snapshot: snap1})
	if err != nil || string(v1) != "val_v1" {
		t.Fatalf("snap1 expected val_v1, got %v, %s", err, v1)
	}

	// Read via snap2 -> val_v2
	v2, err := db.GetWithOptions([]byte("snap_key"), &ReadOptions{Snapshot: snap2})
	if err != nil || string(v2) != "val_v2" {
		t.Fatalf("snap2 expected val_v2, got %v, %s", err, v2)
	}

	// Standard Get -> val_v3
	v3, err := db.Get([]byte("snap_key"))
	if err != nil || string(v3) != "val_v3" {
		t.Fatalf("standard Get expected val_v3, got %v, %s", err, v3)
	}
}

// TestSnapshotAfterDelete verifies snapshot still sees key deleted after snapshot creation.
func TestSnapshotAfterDelete(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("del_key"), []byte("alive"))
	snap := db.GetSnapshot()

	db.Delete([]byte("del_key"))

	// Snapshot read -> alive
	v, err := db.GetWithOptions([]byte("del_key"), &ReadOptions{Snapshot: snap})
	if err != nil || string(v) != "alive" {
		t.Fatalf("snapshot expected alive after delete, got %v, %s", err, v)
	}

	// Standard read -> ErrNotFound
	_, err = db.Get([]byte("del_key"))
	if err != ErrNotFound {
		t.Fatalf("standard read expected ErrNotFound, got %v", err)
	}
}

// TestCompactionMerge verifies overlapping keys across multiple SSTable flushes
// are correctly merged during compaction.
func TestCompactionMerge(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Flush 1: keys 0..99 = val_old
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("ckey-%03d", i)), []byte("val_old"))
	}
	db.freezeMemtable()
	time.Sleep(50 * time.Millisecond)

	// Flush 2: keys 50..149 = val_new
	for i := 50; i < 150; i++ {
		db.Put([]byte(fmt.Sprintf("ckey-%03d", i)), []byte("val_new"))
	}
	db.freezeMemtable()
	time.Sleep(50 * time.Millisecond)

	// Perform level 0 compaction
	if err := db.CompactLevel(0); err != nil {
		t.Fatalf("CompactLevel(0) failed: %v", err)
	}

	// Verify entries 0..49 = val_old, 50..149 = val_new
	for i := 0; i < 150; i++ {
		k := []byte(fmt.Sprintf("ckey-%03d", i))
		got, err := db.Get(k)
		if err != nil {
			t.Fatalf("Get at %d after compaction failed: %v", i, err)
		}
		expected := "val_old"
		if i >= 50 {
			expected = "val_new"
		}
		if string(got) != expected {
			t.Fatalf("Compaction merge mismatch at %d: expected %s, got %s", i, expected, got)
		}
	}
}

// TestCompactionFileCleanup verifies that obsolete SSTable files are physically
// deleted immediately after compaction completes (verifying our cleanup fix!).
func TestCompactionFileCleanup(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Produce 3 small SSTables
	for f := 0; f < 3; f++ {
		for i := 0; i < 20; i++ {
			db.Put([]byte(fmt.Sprintf("clean-key-%03d", i)), []byte(fmt.Sprintf("v%d", f)))
		}
		db.freezeMemtable()
		time.Sleep(50 * time.Millisecond)
	}

	// Count .sst files before compaction
	filesBefore, _ := filepath.Glob(filepath.Join(dir, "*.sst"))
	if len(filesBefore) < 3 {
		t.Fatalf("expected at least 3 sst files before compaction, got %d", len(filesBefore))
	}

	// Run compaction
	if err := db.CompactLevel(0); err != nil {
		t.Fatalf("CompactLevel failed: %v", err)
	}

	// Count .sst files after compaction: old files should be gone immediately
	filesAfter, _ := filepath.Glob(filepath.Join(dir, "*.sst"))
	for _, oldFile := range filesBefore {
		if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
			t.Fatalf("obsolete sstable file %s was NOT deleted immediately after compaction", oldFile)
		}
	}

	if len(filesAfter) >= len(filesBefore) {
		t.Fatalf("expected fewer sst files after compaction: before=%d, after=%d", len(filesBefore), len(filesAfter))
	}
}

// TestCompactManifest verifies that CompactManifest safely rewrites the MANIFEST
// and that re-opening the DB recovers the exact version state.
func TestCompactManifest(t *testing.T) {
	dir := t.TempDir()
	{
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			db.Put([]byte(fmt.Sprintf("mkey-%03d", i)), []byte("mval"))
		}
		db.freezeMemtable()
		time.Sleep(50 * time.Millisecond)

		if err := db.CompactManifest(); err != nil {
			t.Fatalf("CompactManifest failed: %v", err)
		}
		db.Close()
	}

	// Re-open DB
	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("Re-open DB after CompactManifest failed: %v", err)
	}
	defer db2.Close()

	for i := 0; i < 50; i++ {
		k := []byte(fmt.Sprintf("mkey-%03d", i))
		v, err := db2.Get(k)
		if err != nil || string(v) != "mval" {
			t.Fatalf("Get after CompactManifest recovery failed at %d: %v, got %s", i, err, v)
		}
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkTTLCheck(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	n := 10_000
	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("ttl-%05d", i))
		v := []byte("ttl-val")
		db.PutWithTTL(k, v, 1*time.Hour)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % n
		k := []byte(fmt.Sprintf("ttl-%05d", idx))
		db.Get(k)
	}
}
