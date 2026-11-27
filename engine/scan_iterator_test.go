package engine

import "testing"

func TestRangeScanSnapshot(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("a"), []byte("1"))
	db.Put([]byte("b"), []byte("2"))
	db.Put([]byte("c"), []byte("3"))

	snap := db.GetSnapshot()

	db.Put([]byte("d"), []byte("4"))

	it, _ := db.NewRangeIterator(
		[]byte("a"),
		[]byte("d"),
		&ReadOptions{Snapshot: snap},
	)
	defer it.Close()

	it.SeekToFirst()

	var keys []string
	for it.Valid() {
		keys = append(keys, string(it.Key()))
		it.Next()
	}

	if len(keys) != 3 {
		t.Fatalf("expected 3 keys, got %v", keys)
	}
}

func TestPrefixScan(t *testing.T) {
	dir := t.TempDir()
	db, _ := Open(dir)

	db.Put([]byte("user:1"), []byte("a"))
	db.Put([]byte("user:2"), []byte("b"))
	db.Put([]byte("sys:1"), []byte("x"))

	it, _ := db.NewPrefixIterator(
		[]byte("user:"),
		nil,
	)

	it.SeekToFirst()

	var keys []string
	for it.Valid() {
		keys = append(keys, string(it.Key()))
		it.Next()
	}

	if len(keys) != 2 {
		t.Fatalf("unexpected keys: %v", keys)
	}
	_ = it.Close()
	_ = db.Close()
}

func TestRangeAndPrefixSeek(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	db, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, k := range []string{"a:1", "b:1", "b:2", "b:3", "c:1", "d:1"} {
		if err := db.Put([]byte(k), []byte("val-"+k)); err != nil {
			t.Fatal(err)
		}
	}

	pit, err := db.NewPrefixIterator([]byte("b:"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pit.Close()

	var pkeys []string
	for pit.SeekToFirst(); pit.Valid(); pit.Next() {
		pkeys = append(pkeys, string(pit.Key()))
	}
	if len(pkeys) != 3 || pkeys[0] != "b:1" || pkeys[2] != "b:3" {
		t.Fatalf("unexpected prefix scan keys: %v", pkeys)
	}

	pit.Seek([]byte("b:2"))
	if !pit.Valid() || string(pit.Key()) != "b:2" {
		t.Fatalf("expected Seek(b:2) -> b:2, valid=%v key=%q", pit.Valid(), pit.Key())
	}

	rit, err := db.NewRangeIterator([]byte("b:2"), []byte("d:1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rit.Close()

	var rkeys []string
	for rit.SeekToFirst(); rit.Valid(); rit.Next() {
		rkeys = append(rkeys, string(rit.Key()))
	}
	if len(rkeys) != 3 || rkeys[0] != "b:2" || rkeys[2] != "c:1" {
		t.Fatalf("unexpected range scan keys: %v", rkeys)
	}
}
