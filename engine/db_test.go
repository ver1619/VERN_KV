package engine

import (
	"testing"
)

func TestDBPutGetDelete(t *testing.T) {
	dir := t.TempDir()

	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Verify Put.
	if err := db.Put([]byte("a"), []byte("1")); err != nil {
		t.Fatal(err)
	}

	// Verify Get.
	val, err := db.Get([]byte("a"))
	if err != nil {
		t.Fatal(err)
	}
	if string(val) != "1" {
		t.Fatalf("unexpected value")
	}

	// Verify Delete.
	if err := db.Delete([]byte("a")); err != nil {
		t.Fatal(err)
	}

	// Verify Get returns ErrNotFound after Delete.
	_, err = db.Get([]byte("a"))
	if err != ErrNotFound {
		t.Fatalf("expected not found")
	}
}

func TestDBRecovery(t *testing.T) {
	dir := t.TempDir()

	{
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		db.Put([]byte("x"), []byte("y"))
		db.simulateCrashForTest()
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	val, err := db2.Get([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if string(val) != "y" {
		t.Fatalf("recovery failed")
	}
}

func TestGetWithSnapshot(t *testing.T) {
	dir := t.TempDir()

	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("a"), []byte("v1"))

	snap := db.GetSnapshot()

	db.Put([]byte("a"), []byte("v2"))

	// Snapshot sees old value.
	val, err := db.GetWithOptions([]byte("a"), &ReadOptions{Snapshot: snap})
	if err != nil {
		t.Fatal(err)
	}
	if string(val) != "v1" {
		t.Fatalf("expected v1, got %s", val)
	}

	// Standard read sees new value.
	val2, err := db.GetWithOptions([]byte("a"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(val2) != "v2" {
		t.Fatalf("expected v2, got %s", val2)
	}
}

func TestSnapshotDeleteVisibility(t *testing.T) {
	dir := t.TempDir()

	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Put([]byte("x"), []byte("1"))

	snap := db.GetSnapshot()

	db.Delete([]byte("x"))

	// Snapshot retains deleted value.
	val, err := db.GetWithOptions([]byte("x"), &ReadOptions{Snapshot: snap})
	if err != nil {
		t.Fatal(err)
	}
	if string(val) != "1" {
		t.Fatalf("expected value before delete")
	}

	// Standard read confirms deletion.
	_, err = db.GetWithOptions([]byte("x"), nil)
	if err != ErrNotFound {
		t.Fatalf("expected not found after delete")
	}
}

func TestImmutableMemtableReadVisibility(t *testing.T) {
	dir := t.TempDir()
	db, _ := Open(dir)

	db.Put([]byte("a"), []byte("1"))

	// Freeze memtable.
	db.freezeMemtable()

	// Write to new memtable.
	db.Put([]byte("b"), []byte("2"))

	v1, err := db.Get([]byte("a"))
	if err != nil || string(v1) != "1" {
		t.Fatalf("expected to read from immutable memtable")
	}

	v2, err := db.Get([]byte("b"))
	if err != nil || string(v2) != "2" {
		t.Fatalf("expected to read from active memtable")
	}
	_ = db.Close()
}

func TestTableCacheReuseAndGroupCommit(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = true
	opts.MemtableSizeLimit = 2048

	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Concurrent synced writes exercise group commit coalescing.
	errCh := make(chan error, 8)
	for g := 0; g < 8; g++ {
		go func(id int) {
			for i := 0; i < 10; i++ {
				k := []byte{byte('a' + id), byte('0' + i)}
				if err := db.Put(k, []byte("payload-value")); err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}(g)
	}
	for g := 0; g < 8; g++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent synced Put failed: %v", err)
		}
	}

	db.freezeMemtable()
	db.MaybeScheduleFlush()

	// Repeated lookups reuse cached SSTable readers.
	for round := 0; round < 3; round++ {
		for g := 0; g < 8; g++ {
			for i := 0; i < 10; i++ {
				k := []byte{byte('a' + g), byte('0' + i)}
				v, err := db.Get(k)
				if err != nil || string(v) != "payload-value" {
					t.Fatalf("Get(%q) failed: %q err=%v", k, v, err)
				}
			}
		}
	}
}
