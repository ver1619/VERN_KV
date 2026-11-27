package engine_test

import (
	"testing"
	"github.com/ver1619/VERN_KV/engine"
)

func TestWriteBatch(t *testing.T) {
	dir := t.TempDir()

	db, err := engine.Open(dir)
	if err != nil {
		t.Fatalf("Failed to open DB: %v", err)
	}
	defer db.Close()

	batch := engine.NewWriteBatch()
	batch.Put([]byte("key1"), []byte("value1"))
	batch.Put([]byte("key2"), []byte("value2"))
	batch.Delete([]byte("key1"))

	if batch.Count() != 3 {
		t.Errorf("Expected 3 ops in batch, got %d", batch.Count())
	}

	err = db.CommitBatch(batch)
	if err != nil {
		t.Fatalf("Failed to commit batch: %v", err)
	}

	// Verify key1 is deleted
	_, err = db.Get([]byte("key1"))
	if err != engine.ErrNotFound {
		t.Errorf("Expected key1 to be not found, got err: %v", err)
	}

	// Verify key2 exists
	val, err := db.Get([]byte("key2"))
	if err != nil {
		t.Errorf("Failed to get key2: %v", err)
	}
	if string(val) != "value2" {
		t.Errorf("Expected value2, got %s", val)
	}
}
