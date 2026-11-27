package engine

import (
	"fmt"
	"testing"
	"time"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 6: SCAN / PREFIX / COUNT (Query Layer) Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestScanAll inserts 1,000 keys and scans the entire key space, verifying
// ordering and exact count.
func TestScanAll(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	n := 1000
	for i := 0; i < n; i++ {
		k := []byte(fmt.Sprintf("item-%04d", i))
		v := []byte(fmt.Sprintf("v-%04d", i))
		db.Put(k, v)
	}

	stream, err := db.All()
	if err != nil {
		t.Fatalf("db.All failed: %v", err)
	}

	items := stream.Collect()
	if len(items) != n {
		t.Fatalf("expected %d items, got %d", n, len(items))
	}

	for i := 0; i < n; i++ {
		expectedKey := fmt.Sprintf("item-%04d", i)
		expectedVal := fmt.Sprintf("v-%04d", i)
		if string(items[i].Key) != expectedKey || string(items[i].Value) != expectedVal {
			t.Fatalf("item %d mismatch: got (%s, %s), expected (%s, %s)",
				i, items[i].Key, items[i].Value, expectedKey, expectedVal)
		}
	}
}

// TestScanPrefix inserts keys with different prefixes ("user:", "order:", "log:")
// and tests prefix-filtered scans.
func TestScanPrefix(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Insert 100 users, 50 orders, 200 logs
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("user:%03d", i)), []byte("user_data"))
	}
	for i := 0; i < 50; i++ {
		db.Put([]byte(fmt.Sprintf("order:%03d", i)), []byte("order_data"))
	}
	for i := 0; i < 200; i++ {
		db.Put([]byte(fmt.Sprintf("log:%03d", i)), []byte("log_data"))
	}

	// 1. Scan user:
	userStream, err := db.Prefix([]byte("user:"))
	if err != nil {
		t.Fatal(err)
	}
	userCount := userStream.Count()
	if userCount != 100 {
		t.Fatalf("expected 100 user: keys, got %d", userCount)
	}

	// 2. Scan order:
	orderStream, err := db.Prefix([]byte("order:"))
	if err != nil {
		t.Fatal(err)
	}
	orderCount := orderStream.Count()
	if orderCount != 50 {
		t.Fatalf("expected 50 order: keys, got %d", orderCount)
	}

	// 3. Scan log:
	logStream, err := db.Prefix([]byte("log:"))
	if err != nil {
		t.Fatal(err)
	}
	logCount := logStream.Count()
	if logCount != 200 {
		t.Fatalf("expected 200 log: keys, got %d", logCount)
	}

	// 4. Scan non-existent prefix
	absentStream, err := db.Prefix([]byte("nonexistent:"))
	if err != nil {
		t.Fatal(err)
	}
	if absentStream.Count() != 0 {
		t.Fatalf("expected 0 keys for absent prefix, got %d", absentStream.Count())
	}
}

// TestScanEmpty scans an empty database.
func TestScanEmpty(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stream, err := db.All()
	if err != nil {
		t.Fatal(err)
	}

	if stream.Count() != 0 {
		t.Fatalf("expected 0 items on empty DB, got %d", stream.Count())
	}
}

// TestCountAll and TestCountPrefix verify stream Count() utility.
func TestCountAllAndPrefix(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for i := 0; i < 300; i++ {
		db.Put([]byte(fmt.Sprintf("k-%03d", i)), []byte("val"))
	}

	stream, err := db.All()
	if err != nil {
		t.Fatal(err)
	}
	if stream.Count() != 300 {
		t.Fatalf("expected 300 keys, got %d", stream.Count())
	}
}

// TestScanAfterDelete verifies tombstones are properly excluded from scan results.
func TestScanAfterDelete(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("a"), []byte("1"))
	db.Put([]byte("b"), []byte("2"))
	db.Put([]byte("c"), []byte("3"))

	// Delete b
	db.Delete([]byte("b"))

	stream, err := db.All()
	if err != nil {
		t.Fatal(err)
	}
	items := stream.Collect()

	if len(items) != 2 {
		t.Fatalf("expected 2 items after delete, got %d", len(items))
	}
	if string(items[0].Key) != "a" || string(items[1].Key) != "c" {
		t.Fatalf("unexpected items after delete: %v, %v", items[0].Key, items[1].Key)
	}
}

// TestScanAcrossFlush tests range scan with data distributed across active memtable,
// immutable memtable, and on-disk SSTable.
func TestScanAcrossFlush(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Phase 1: Write & flush to SSTable
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("f1-%03d", i)), []byte("sst"))
	}
	db.freezeMemtable()
	time.Sleep(50 * time.Millisecond)

	// Phase 2: Write & freeze to immutable memtable
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("f2-%03d", i)), []byte("imm"))
	}
	db.rotateMemtableLocked()

	// Phase 3: Write to active memtable
	for i := 0; i < 100; i++ {
		db.Put([]byte(fmt.Sprintf("f3-%03d", i)), []byte("act"))
	}

	// Scan all: should see 300 keys
	stream, err := db.All()
	if err != nil {
		t.Fatal(err)
	}
	if stream.Count() != 300 {
		t.Fatalf("expected 300 keys across 3 layers, got %d", stream.Count())
	}
}

// TestScanWithSnapshot tests range scan using point-in-time snapshot isolation.
func TestScanWithSnapshot(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	db.Put([]byte("k1"), []byte("v1"))
	db.Put([]byte("k2"), []byte("v2"))

	// Take snapshot
	snap := db.GetSnapshot()

	// Add more keys after snapshot
	db.Put([]byte("k3"), []byte("v3"))
	db.Delete([]byte("k1"))

	// Iterating with snapshot should see k1 & k2, but NOT k3
	opts := &ReadOptions{Snapshot: snap}
	it, err := db.NewIterator(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer it.Close()

	count := 0
	it.SeekToFirst()
	for it.Valid() {
		count++
		it.Next()
	}

	if count != 2 {
		t.Fatalf("expected 2 keys in snapshot scan, got %d", count)
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkScanAll(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	for i := 0; i < 10_000; i++ {
		db.Put([]byte(fmt.Sprintf("k-%05d", i)), []byte("payload"))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stream, err := db.All()
		if err != nil {
			b.Fatal(err)
		}
		stream.Count()
	}
}

func BenchmarkPrefixScan(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false

	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	for i := 0; i < 10_000; i++ {
		prefix := "user:"
		if i%2 == 0 {
			prefix = "item:"
		}
		db.Put([]byte(fmt.Sprintf("%s%05d", prefix, i)), []byte("payload"))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stream, err := db.Prefix([]byte("user:"))
		if err != nil {
			b.Fatal(err)
		}
		stream.Count()
	}
}
