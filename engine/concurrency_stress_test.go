package engine

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 9: Concurrency Stress Testing
// ──────────────────────────────────────────────────────────────────────────────

// TestConcurrentWriters launches 50 concurrent writer goroutines, each inserting
// 500 unique keys (total 25,000 keys) into a single DB instance.
func TestConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	writers := 50
	keysPerWriter := 500
	var wg sync.WaitGroup

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for i := 0; i < keysPerWriter; i++ {
				k := []byte(fmt.Sprintf("w%02d-k%05d", wid, i))
				v := []byte(fmt.Sprintf("w%02d-v%05d", wid, i))
				if err := db.Put(k, v); err != nil {
					t.Errorf("writer %d failed on key %d: %v", wid, i, err)
				}
			}
		}(w)
	}

	wg.Wait()

	// Verify all 25,000 keys exist.
	for w := 0; w < writers; w++ {
		for i := 0; i < keysPerWriter; i++ {
			k := []byte(fmt.Sprintf("w%02d-k%05d", w, i))
			expected := fmt.Sprintf("w%02d-v%05d", w, i)
			got, err := db.Get(k)
			if err != nil || string(got) != expected {
				t.Fatalf("key w%02d-k%05d check failed: %v, got %s", w, i, err, got)
			}
		}
	}
}

// TestConcurrentReadersWriters launches 10 writer goroutines and 50 reader goroutines
// operating concurrently for 2 seconds.
func TestConcurrentReadersWriters(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Pre-fill 1,000 keys
	for i := 0; i < 1000; i++ {
		db.Put([]byte(fmt.Sprintf("k%04d", i)), []byte("init"))
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// 10 Writers
	for w := 0; w < 10; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(wid)))
			i := 0
			for {
				select {
				case <-stop:
					return
				default:
					idx := rng.Intn(1000)
					k := []byte(fmt.Sprintf("k%04d", idx))
					v := []byte(fmt.Sprintf("w%d-ver%d", wid, i))
					db.Put(k, v)
					i++
				}
			}
		}(w)
	}

	// 50 Readers
	for r := 0; r < 50; r++ {
		wg.Add(1)
		go func(rid int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(rid + 100)))
			for {
				select {
				case <-stop:
					return
				default:
					idx := rng.Intn(1000)
					k := []byte(fmt.Sprintf("k%04d", idx))
					db.Get(k) // Must not panic or race
				}
			}
		}(r)
	}

	time.Sleep(2 * time.Second)
	close(stop)
	wg.Wait()
}

// TestConcurrentScanDuringFlush performs continuous range scans while background
// memtable flushes are being triggered.
func TestConcurrentScanDuringFlush(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Writer triggering flushes
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			k := []byte(fmt.Sprintf("scan-%04d", i))
			v := []byte("flush_data")
			db.Put(k, v)
			if i%200 == 0 {
				db.freezeMemtable()
			}
		}
	}()

	// 10 Scanners
	for s := 0; s < 10; s++ {
		wg.Add(1)
		go func(sid int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					stream, err := db.All()
					if err == nil {
						stream.Count()
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
		}(s)
	}

	time.Sleep(1500 * time.Millisecond)
	close(stop)
	wg.Wait()
}

// TestConcurrentCompactionDuringWrite runs active compactions concurrently with
// heavy writer goroutines.
func TestConcurrentCompactionDuringWrite(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var wg sync.WaitGroup

	// Writer
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 3000; i++ {
			k := []byte(fmt.Sprintf("compact-wr-%04d", i))
			v := []byte("compaction_test_data")
			if err := db.Put(k, v); err != nil {
				t.Errorf("concurrent Put failed: %v", err)
				return
			}
			if i%300 == 0 {
				db.freezeMemtable()
			}
		}
	}()

	// Compactor worker
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			time.Sleep(100 * time.Millisecond)
			if err := db.CompactLevel(0); err != nil {
				t.Errorf("concurrent CompactLevel(0) failed: %v", err)
				return
			}
		}
	}()

	wg.Wait()
}

// TestConcurrentSnapshotReads launches multiple goroutines creating point-in-time
// snapshots and reading from them while writers update the database.
func TestConcurrentSnapshotReads(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Initial data
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("snap-key-%03d", i)), []byte("v0"))
	}

	var wg sync.WaitGroup

	// Writer goroutine constantly mutating keys
	wg.Add(1)
	go func() {
		defer wg.Done()
		for version := 1; version <= 20; version++ {
			for i := 0; i < 100; i++ {
				k := []byte(fmt.Sprintf("snap-key-%03d", i))
				v := []byte(fmt.Sprintf("v%d", version))
				db.Put(k, v)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	// 10 Snapshot Readers
	for r := 0; r < 10; r++ {
		wg.Add(1)
		go func(rid int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				snap := db.GetSnapshot()
				time.Sleep(15 * time.Millisecond)

				// Read snapshot key
				k := []byte(fmt.Sprintf("snap-key-%03d", rid*10))
				val, err := db.GetWithOptions(k, &ReadOptions{Snapshot: snap})
				db.ReleaseSnapshot(snap)
				if err != nil {
					t.Errorf("snapshot read error: %v", err)
				}
				if val == nil {
					t.Errorf("snapshot returned nil value")
				}
			}
		}(r)
	}

	wg.Wait()
}
