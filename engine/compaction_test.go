package engine

import (
	"fmt"
	"testing"
	"time"
)

func TestCompactionL0toL1(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	// Create 5 L0 SSTables by flushing memtables.
	for i := 0; i < 5; i++ {
		key := []byte(fmt.Sprintf("key%d", i))
		val := []byte(fmt.Sprintf("val%d-v1", i))
		db.Put(key, val)

		// Overwrite key0 to verify version precedence.
		if i == 4 {
			db.Put([]byte("key0"), []byte("val0-updated"))
		}

		db.freezeMemtable()
	}

	// Verify background compaction reduces L0 and populates L1.
	var l0, l1 int
	for i := 0; i < 50; i++ {
		db.mu.RLock()
		l0 = len(db.version.Levels[0])
		l1 = len(db.version.Levels[1])
		db.mu.RUnlock()
		if l0 == 1 && l1 == 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	if l0 != 1 || l1 != 1 {
		t.Errorf("Timeout waiting for compaction: L0=%d, L1=%d (want 1, 1)", l0, l1)
	}

	// Data should still be valid
	v, err := db.Get([]byte("key0"))
	if err != nil {
		t.Errorf("Get key0 failed: %v", err)
	} else if string(v) != "val0-updated" {
		t.Errorf("key0: want val0-updated, got %s", string(v))
	}

	// key1 should be present (val1-v1)
	v, err = db.Get([]byte("key1"))
	if err != nil {
		t.Errorf("Get key1 failed: %v", err)
	} else if string(v) != "val1-v1" {
		t.Errorf("key1: want val1-v1, got %s", string(v))
	}
}

func TestGetOrderAcrossLevels(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	opts.L0CompactionTrigger = 100

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. Write v1 and compact L0 -> L1 -> L2
	if err := db.Put([]byte("k1"), []byte("v1")); err != nil {
		t.Fatal(err)
	}
	db.freezeMemtable()
	if err := db.CompactLevel(0); err != nil {
		t.Fatal(err)
	}

	// 2. Write newer v2 into L0 (lower FileNum than the L2 table we create next)
	if err := db.Put([]byte("k1"), []byte("v2")); err != nil {
		t.Fatal(err)
	}
	db.freezeMemtable()

	// 3. Compact L1 -> L2 so L2 gets a higher FileNum than the L0 table
	if err := db.CompactLevel(1); err != nil {
		t.Fatal(err)
	}

	// Point lookup must search L0 before L2 and return v2, not stale v1.
	got, err := db.Get([]byte("k1"))
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(got) != "v2" {
		t.Fatalf("expected newer L0 value v2, got %q", got)
	}
}

func TestTombstoneGC_OverlapWithLowerSmallestKey(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	opts.L0CompactionTrigger = 100

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Put "abcdefgh" (8-byte key, SmallestKey of L2 SSTable) and push it to L2.
	key := []byte("abcdefgh")
	if err := db.Put(key, []byte("old_val")); err != nil {
		t.Fatal(err)
	}
	if err := db.Put([]byte("zzzzzzzz"), []byte("tail")); err != nil {
		t.Fatal(err)
	}
	db.freezeMemtable()
	if err := db.CompactLevel(0); err != nil {
		t.Fatal(err)
	}
	if err := db.CompactLevel(1); err != nil {
		t.Fatal(err)
	}

	// Delete "abcdefgh" and compact L0 -> L1. Tombstone MUST NOT be dropped because L2 has "abcdefgh".
	if err := db.Delete(key); err != nil {
		t.Fatal(err)
	}
	db.freezeMemtable()
	if err := db.CompactLevel(0); err != nil {
		t.Fatal(err)
	}

	_, err = db.Get(key)
	if err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete + L1 compaction (tombstone must not drop), got %v", err)
	}
}

func TestCompactionEmptyOutputAfterTombstoneGC(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	opts.L0CompactionTrigger = 100

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.Delete([]byte("only_tombstone")); err != nil {
		t.Fatal(err)
	}
	db.freezeMemtable()
	if err := db.CompactLevel(0); err != nil {
		t.Fatal(err)
	}

	if tables := db.version.GetAllTables(); len(tables) != 0 {
		t.Fatalf("expected 0 SSTables after GC-ing bottom-most tombstone, got %d", len(tables))
	}
}

func TestCompactionDeduplicatesShadowedVersions(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	opts.L0CompactionTrigger = 100

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Write 50 versions of k1, take a snapshot at v25, write 50 more versions, flush, and compact.
	for i := 1; i <= 50; i++ {
		if err := db.Put([]byte("k1"), []byte(fmt.Sprintf("val-%03d", i))); err != nil {
			t.Fatal(err)
		}
	}
	snap := db.GetSnapshot()
	defer db.ReleaseSnapshot(snap)

	for i := 51; i <= 100; i++ {
		if err := db.Put([]byte("k1"), []byte(fmt.Sprintf("val-%03d", i))); err != nil {
			t.Fatal(err)
		}
	}
	db.freezeMemtable()
	if err := db.CompactLevel(0); err != nil {
		t.Fatal(err)
	}

	// Latest read sees val-100; snapshot still sees val-050.
	latest, err := db.Get([]byte("k1"))
	if err != nil || string(latest) != "val-100" {
		t.Fatalf("expected val-100, got %q (err=%v)", latest, err)
	}
	snapVal, err := db.GetWithOptions([]byte("k1"), &ReadOptions{Snapshot: snap})
	if err != nil || string(snapVal) != "val-050" {
		t.Fatalf("expected snapshot val-050, got %q (err=%v)", snapVal, err)
	}

	// Verify versions <= snap.ReadSeq were deduplicated down to 1 entry in L1.
	tables := db.version.GetAllTables()
	if len(tables) != 1 {
		t.Fatalf("expected 1 compacted L1 table, got %d", len(tables))
	}
	// Release snapshot and compact L1 -> L2: only 1 version (val-100) should remain.
	db.ReleaseSnapshot(snap)
	if err := db.CompactLevel(1); err != nil {
		t.Fatal(err)
	}
	latest, err = db.Get([]byte("k1"))
	if err != nil || string(latest) != "val-100" {
		t.Fatalf("expected val-100 after L1->L2 dedup, got %q (err=%v)", latest, err)
	}
}
