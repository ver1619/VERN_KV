package engine_test

import (
	"testing"
	"time"
	"github.com/ver1619/VERN_KV/engine"
)

func TestDBStats(t *testing.T) {
	dir := t.TempDir()

	db, err := engine.Open(dir, &engine.Config{
		WalDir:              "wal",
		MemtableSizeLimit:   4096, // very small memtable to trigger flushes
		L0CompactionTrigger: 2,
		L1MaxBytes:          10000,
		BlockSize:           4096,
		SyncWrites:          false,
	})
	if err != nil {
		t.Fatalf("Failed to open DB: %v", err)
	}
	defer db.Close()

	// 1. Put
	db.Put([]byte("key1"), []byte("value1"))
	db.Put([]byte("key2"), []byte("value2"))
	
	// 2. Get
	db.Get([]byte("key1"))
	
	// 3. Delete
	db.Delete([]byte("key2"))
	
	// 4. Scan
	stream, _ := db.Scan([]byte("k"), []byte("z"))
	stream.Count()

	// Check basic stats
	stats := db.Stats()
	if stats.PutCount != 2 {
		t.Errorf("Expected 2 puts, got %d", stats.PutCount)
	}
	if stats.GetCount != 1 {
		t.Errorf("Expected 1 get, got %d", stats.GetCount)
	}
	if stats.DeleteCount != 1 {
		t.Errorf("Expected 1 delete, got %d", stats.DeleteCount)
	}
	if stats.ScanCount != 1 {
		t.Errorf("Expected 1 scan, got %d", stats.ScanCount)
	}

	// Trigger flush by adding more data
	for i := 0; i < 500; i++ {
		db.Put([]byte("flushkey"), make([]byte, 100))
	}

	// Wait for background flush
	for i := 0; i < 100; i++ {
		stats = db.Stats()
		if stats.FlushCount > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if stats.FlushCount == 0 {
		t.Errorf("Expected flush to occur")
	}
}
