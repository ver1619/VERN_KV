package engine_test

import (
	"testing"
	"time"
	"github.com/ver1619/VERN_KV/engine"
)

func TestTTL(t *testing.T) {
	dir := t.TempDir()

	db, err := engine.Open(dir)
	if err != nil {
		t.Fatalf("Failed to open DB: %v", err)
	}
	defer db.Close()

	// Put with 300ms TTL (tolerant of fsync scheduling latency)
	err = db.PutWithTTL([]byte("expiring_key"), []byte("value"), 300*time.Millisecond)
	if err != nil {
		t.Fatalf("PutWithTTL failed: %v", err)
	}

	// Should exist immediately
	val, err := db.Get([]byte("expiring_key"))
	if err != nil {
		t.Fatalf("Expected key to exist immediately, got error: %v", err)
	}
	if string(val) != "value" {
		t.Fatalf("Expected 'value', got '%s'", val)
	}

	// Wait for expiration
	time.Sleep(400 * time.Millisecond)

	// Should not exist
	_, err = db.Get([]byte("expiring_key"))
	if err != engine.ErrNotFound {
		t.Fatalf("Expected ErrNotFound for expired key, got: %v", err)
	}

	// Test with iterators (should be skipped)
	if err := db.PutWithTTL([]byte("expiring_key2"), []byte("value2"), 300*time.Millisecond); err != nil {
		t.Fatalf("PutWithTTL 2 failed: %v", err)
	}

	// Exists in iterator immediately
	count := 0
	it, err := db.NewIterator(nil)
	if err != nil {
		t.Fatalf("NewIterator failed: %v", err)
	}
	for it.SeekToFirst(); it.Valid(); it.Next() {
		count++
	}
	_ = it.Close()
	if count != 1 {
		t.Fatalf("Expected 1 item in iterator, got %d", count)
	}

	// Wait for expiration
	time.Sleep(400 * time.Millisecond)

	// Iterator should skip it
	count = 0
	it, err = db.NewIterator(nil)
	if err != nil {
		t.Fatalf("NewIterator failed: %v", err)
	}
	for it.SeekToFirst(); it.Valid(); it.Next() {
		count++
	}
	_ = it.Close()
	if count != 0 {
		t.Fatalf("Expected 0 items in iterator after expiration, got %d", count)
	}
}

func TestTTLCrashRecovery(t *testing.T) {
	dir := t.TempDir()

	db, err := engine.Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	if err := db.PutWithTTL([]byte("ttl_persist"), []byte("alive_after_reopen"), 5*time.Second); err != nil {
		t.Fatalf("PutWithTTL failed: %v", err)
	}
	if err := db.PutWithTTL([]byte("ttl_short"), []byte("gone_after_sleep"), 100*time.Millisecond); err != nil {
		t.Fatalf("PutWithTTL short failed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	time.Sleep(150 * time.Millisecond)

	db2, err := engine.Open(dir)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer db2.Close()

	val, err := db2.Get([]byte("ttl_persist"))
	if err != nil || string(val) != "alive_after_reopen" {
		t.Fatalf("expected ttl_persist to survive WAL replay, got %q, err=%v", val, err)
	}

	_, err = db2.Get([]byte("ttl_short"))
	if err != engine.ErrNotFound {
		t.Fatalf("expected expired ttl_short to return ErrNotFound after WAL replay, got %v", err)
	}
}
