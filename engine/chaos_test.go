package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 10: Chaos & Fault-Injection Tests
// ──────────────────────────────────────────────────────────────────────────────

// simulateCrashForTest releases open OS file handles without running DB.Close()
// shutdown hooks so in-process crash recovery tests work on Windows too.
func (db *DB) simulateCrashForTest() {
	db.closed.Store(true)
	db.writeWg.Wait()
	db.bgWg.Wait()
	if db.tableCache != nil {
		db.tableCache.CloseAll()
	}
	if db.wal != nil {
		_ = db.wal.Close()
	}
	if db.manifest != nil {
		_ = db.manifest.Close()
	}
	_ = releaseFileLock(db.lockFile)
	db.lockFile = nil
}

// TestChaosRandomCrashRecovery simulates an abrupt server crash (killing process without Close())
// and verifies that re-opening the database recovers all WAL-committed entries.
func TestChaosRandomCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = true // Ensure WAL is synced to disk for durability crash safety

	n := 1000

	// Step 1: Write entries to DB and simulate crash (omit db.Close())
	{
		db, err := Open(dir, opts)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			k := []byte(fmt.Sprintf("crash-k-%05d", i))
			v := []byte(fmt.Sprintf("crash-v-%05d", i))
			if err := db.Put(k, v); err != nil {
				t.Fatalf("Put failed before crash at %d: %v", i, err)
			}
		}
		// Skip graceful db.Close() while releasing raw Windows/POSIX OS handles.
		db.simulateCrashForTest()
	}

	// Step 2: Re-open DB and verify recovery from WAL
	db2, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("Open after crash failed: %v", err)
	}
	defer db2.Close()

	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("crash-k-%05d", i))
		expected := fmt.Sprintf("crash-v-%05d", i)
		got, err := db2.Get(k)
		if err != nil {
			t.Fatalf("Get after crash recovery failed at key %d: %v", i, err)
		}
		if string(got) != expected {
			t.Fatalf("Recovery data corruption at %d: expected %s, got %s", i, expected, got)
		}
	}
}

// TestChaosManifestCorruption injects garbage bytes into MANIFEST and verifies
// that Open() returns a clean error instead of panicking.
func TestChaosManifestCorruption(t *testing.T) {
	dir := t.TempDir()
	{
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		db.Put([]byte("key1"), []byte("val1"))
		db.freezeMemtable()
		time.Sleep(50 * time.Millisecond)
		db.CompactManifest()
		db.Close()
	}

	manifestPath := filepath.Join(dir, "MANIFEST")
	raw, err := os.ReadFile(manifestPath)
	if err != nil || len(raw) == 0 {
		t.Fatalf("expected non-empty MANIFEST, got size %d, err %v", len(raw), err)
	}

	// Corrupt first 4 bytes (CRC)
	raw[0] ^= 0xFF
	raw[1] ^= 0xFF
	os.WriteFile(manifestPath, raw, 0600)

	// Re-opening DB with corrupt manifest should return an error
	_, err = Open(dir)
	if err == nil {
		t.Fatal("expected Open to return error for corrupted MANIFEST, got nil")
	}
}

// TestChaosWALCorruption corrupts the tail of a WAL segment file and verifies
// that recovery gracefully recovers all valid records up to the point of corruption.
func TestChaosWALCorruption(t *testing.T) {
	dir := t.TempDir()
	walDir := filepath.Join(dir, "wal")

	{
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			db.Put([]byte(fmt.Sprintf("wal-k-%03d", i)), []byte("valid"))
		}
		db.Close()
	}

	// Locate WAL file
	files, _ := os.ReadDir(walDir)
	var walPath string
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".log" {
			walPath = filepath.Join(walDir, f.Name())
			break
		}
	}

	if walPath == "" {
		t.Fatal("no WAL file found")
	}

	// Append corrupt garbage bytes to tail of WAL
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("\xDE\xAD\xBE\xEF\x00\x11\x22\x33-corrupt-tail"))
	f.Close()

	// Re-open DB: should recover up to point of corruption without failing
	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed on WAL corruption: %v", err)
	}
	defer db2.Close()

	// Verify all 50 valid keys written before corruption were successfully recovered
	for i := 0; i < 50; i++ {
		k := []byte(fmt.Sprintf("wal-k-%03d", i))
		val, err := db2.Get(k)
		if err != nil || string(val) != "valid" {
			t.Fatalf("key wal-k-%03d lost due to tail corruption: %v, got %s", i, err, val)
		}
	}
}

// TestChaosSSTableCorruption corrupts an SSTable file and verifies that
// queries return an error without causing a runtime panic.
func TestChaosSSTableCorruption(t *testing.T) {
	dir := t.TempDir()
	{
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 100; i++ {
			db.Put([]byte(fmt.Sprintf("sst-k-%03d", i)), []byte("sst_data"))
		}
		db.freezeMemtable()
		time.Sleep(50 * time.Millisecond)
		db.Close()
	}

	// Corrupt SSTable file
	files, _ := filepath.Glob(filepath.Join(dir, "*.sst"))
	if len(files) == 0 {
		t.Fatal("no SSTable files found")
	}

	sstPath := files[0]
	raw, err := os.ReadFile(sstPath)
	if err != nil {
		t.Fatal(err)
	}

	// Corrupt middle of SSTable
	if len(raw) > 50 {
		raw[50] ^= 0xFF
		raw[51] ^= 0xFF
	}
	os.WriteFile(sstPath, raw, 0600)

	// Open DB and query corrupted table — must not panic
	db2, err := Open(dir)
	if err != nil {
		t.Logf("Open returned error on corrupted SSTable: %v", err)
		return
	}
	defer db2.Close()

	// Perform scan and get — should return an error rather than silently succeeding or panicking
	if _, getErr := db2.Get([]byte("sst-k-010")); getErr == nil {
		t.Fatal("expected Get on corrupted SSTable to return an error, got nil")
	}
	if it, itErr := db2.NewIterator(nil); itErr == nil {
		count := 0
		for it.SeekToFirst(); it.Valid(); it.Next() {
			count++
		}
		_ = it.Close()
		if count == 100 {
			t.Fatal("expected corrupted SSTable scan to abort before yielding all 100 entries")
		}
	}
}
