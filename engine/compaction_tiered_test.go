package engine

import (
	"testing"
)

func TestCompactionL1ToL2(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	opts.L0CompactionTrigger = 100

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	// Empty level compaction should succeed cleanly.
	if err := db.CompactLevel(1); err != nil {
		t.Fatalf("CompactLevel(1) on empty DB returned error: %v", err)
	}

	// Populate L0 -> L1 -> L2 and verify data integrity.
	if err := db.Put([]byte("tier-a"), []byte("val-a")); err != nil {
		t.Fatal(err)
	}
	if err := db.Put([]byte("tier-b"), []byte("val-b")); err != nil {
		t.Fatal(err)
	}
	db.freezeMemtable()
	if err := db.CompactLevel(0); err != nil {
		t.Fatalf("CompactLevel(0) failed: %v", err)
	}
	if err := db.CompactLevel(1); err != nil {
		t.Fatalf("CompactLevel(1) failed: %v", err)
	}

	db.mu.RLock()
	l1Count := len(db.version.Levels[1])
	l2Count := len(db.version.Levels[2])
	db.mu.RUnlock()
	if l1Count != 0 || l2Count == 0 {
		t.Fatalf("expected L1=0, L2>0 after L1->L2 compaction; got L1=%d, L2=%d", l1Count, l2Count)
	}

	got, err := db.Get([]byte("tier-a"))
	if err != nil || string(got) != "val-a" {
		t.Fatalf("Get tier-a after L1->L2 compaction: got %q, err=%v", got, err)
	}
}
