package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ver1619/VERN_KV/engine"
)

func resetCLIState() {
	if isOpen && db != nil {
		_ = db.Close()
	}
	db = nil
	isOpen = false
	inBatch = false
	currentBatch = nil
	openPath = ""
	configBuffer = nil
	isEditingConfig = false
}

func TestCLIBasicWorkflowAndBatch(t *testing.T) {
	resetCLIState()
	defer resetCLIState()

	dir := t.TempDir()
	handleCommand("OPEN " + dir)
	if !isOpen || db == nil {
		t.Fatal("expected database to be opened")
	}

	handleCommand("PUT user:1 Alice Smith")
	got, err := db.Get([]byte("user:1"))
	if err != nil || string(got) != "Alice Smith" {
		t.Fatalf("expected 'Alice Smith', got %q (err=%v)", got, err)
	}

	handleCommand("BATCH")
	if !inBatch {
		t.Fatal("expected inBatch true")
	}
	handleCommand("PUT batch:1 v1")
	handleCommand("PUTEX batch:ttl vttl 10")
	handleCommand("DELETE user:1")
	handleCommand("END")
	if inBatch {
		t.Fatal("expected inBatch false after END")
	}

	if _, err := db.Get([]byte("user:1")); err != engine.ErrNotFound {
		t.Fatalf("expected user:1 deleted by batch, got %v", err)
	}
	if v, err := db.Get([]byte("batch:ttl")); err != nil || string(v) != "vttl" {
		t.Fatalf("expected batch:ttl vttl, got %q (err=%v)", v, err)
	}

	// Test DUMP / RESTORE
	dumpFile := filepath.Join(t.TempDir(), "dump.json")
	handleCommand("DUMP " + dumpFile)
	if _, err := os.Stat(dumpFile); err != nil {
		t.Fatalf("expected dump file created: %v", err)
	}
	handleCommand("DELETE batch:1")
	handleCommand("RESTORE " + dumpFile)
	if v, err := db.Get([]byte("batch:1")); err != nil || string(v) != "v1" {
		t.Fatalf("expected batch:1 restored, got %q (err=%v)", v, err)
	}

	// Test Config Edit & Save
	handleCommand("EDIT .config")
	if !isEditingConfig {
		t.Fatal("expected isEditingConfig true")
	}
	handleCommand("SET 5 Sync Mode = buffered")
	handleCommand("SAVE .config")
	if isEditingConfig {
		t.Fatal("expected isEditingConfig false after SAVE .config")
	}

	handleCommand("GET batch:ttl batch:1")
	handleCommand("DELETE batch:ttl batch:missing")
	if _, err := db.Get([]byte("batch:ttl")); err != engine.ErrNotFound {
		t.Fatalf("expected batch:ttl deleted by multi-key DELETE, got %v", err)
	}

	handleCommand("CLOSE")
	if isOpen || db != nil {
		t.Fatal("expected database closed after CLOSE")
	}
}

func TestCLIPutExAndStats(t *testing.T) {
	resetCLIState()
	defer resetCLIState()

	dir := t.TempDir()
	handleCommand("OPEN " + dir)
	handleCommand("PUTEX temp:key hello 1")
	if v, err := db.Get([]byte("temp:key")); err != nil || string(v) != "hello" {
		t.Fatalf("expected hello before expiry, got %q (err=%v)", v, err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := db.Get([]byte("temp:key")); err != engine.ErrNotFound {
		t.Fatalf("expected ErrNotFound after expiry, got %v", err)
	}

	// Verify STATS runs cleanly without panic
	handleCommand("STATS")
	handleCommand("STATS --debug")
}
