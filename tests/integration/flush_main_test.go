package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ver1619/VERN_KV/engine"
)

func TestAutoFlushKeyTrigger(t *testing.T) {
	dir := t.TempDir()
	opts := engine.DefaultConfig()
	opts.SyncWrites = false
	db, err := engine.Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Fill memtable to trigger auto-flush.
	val := make([]byte, 1000)
	for i := 0; i < 4500; i++ {
		key := []byte(fmt.Sprintf("k%09d", i))
		if err := db.Put(key, val); err != nil {
			t.Fatal(err)
		}
	}

	// Wait for background flush.
	time.Sleep(2 * time.Second)

	// Check for SST files
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	sstCount := 0
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".sst" {
			sstCount++
		}
	}

	if sstCount == 0 {
		t.Fatalf("Expected auto-flush to create SST files")
	}
}
