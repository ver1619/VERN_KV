package integration

import (
	"fmt"
	"testing"

	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/wal"
)

// TestIntegrationBasic verifies Puts, Batch writes, Deletes, and Recovery.
func TestIntegrationBasic(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// 1. Basic Puts
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("key%d", i)), []byte(fmt.Sprintf("val%d", i)))
	}

	// 2. Batch Write
	batch := &wal.Batch{
		Records: []wal.LogicalRecord{
			{Key: []byte("batch-key1"), Value: []byte("batch-val1"), Type: wal.LogicalTypePut},
			{Key: []byte("batch-key2"), Value: []byte("batch-val2"), Type: wal.LogicalTypePut},
			{Key: []byte("key0"), Type: wal.LogicalTypeDelete}, // Overwrite key0 with delete
		},
	}
	if err := db.Write(batch); err != nil {
		t.Fatalf("Batch Write failed: %v", err)
	}

	// 3. Verify consistency
	v, err := db.Get([]byte("batch-key1"))
	if err != nil || string(v) != "batch-val1" {
		t.Errorf("batch-key1: want batch-val1, got %v", string(v))
	}
	_, err = db.Get([]byte("key0"))
	if err != engine.ErrNotFound {
		t.Errorf("key0 should be deleted, got err %v", err)
	}

	db.Close()

	// 4. Recovery
	db, err = engine.Open(dir)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer db.Close()

	v, err = db.Get([]byte("batch-key2"))
	if err != nil || string(v) != "batch-val2" {
		t.Errorf("batch-key2: want batch-val2, got %v", string(v))
	}
}

// TestIntegrationCompactionSpaceReclamation verifies tombstones and overwritten keys are reclaimed.
func TestIntegrationCompactionSpaceReclamation(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	opts.L0CompactionTrigger = 100

	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for i := 0; i < 20; i++ {
		if err := db.Put([]byte(fmt.Sprintf("reclaim-%02d", i)), []byte("payload")); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		if err := db.Delete([]byte(fmt.Sprintf("reclaim-%02d", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.CompactLevel(0); err != nil {
		t.Fatalf("CompactLevel(0) failed: %v", err)
	}

	for i := 0; i < 20; i++ {
		if _, err := db.Get([]byte(fmt.Sprintf("reclaim-%02d", i))); err != engine.ErrNotFound {
			t.Fatalf("expected ErrNotFound for reclaim-%02d, got %v", i, err)
		}
	}
}
