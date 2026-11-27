package sstable

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/ver1619/VERN_KV/internal"
	"github.com/ver1619/VERN_KV/internal/cache"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 3: SSTable & Bloom Filter Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestSSTableLargeFile creates an SSTable with 100,000 entries and verifies:
// 1. Every entry can be looked up via Seek
// 2. Full scan produces strictly sorted keys
func TestSSTableLargeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large.sst")

	builder, err := NewBuilder(path)
	if err != nil {
		t.Fatal(err)
	}

	n := 100_000
	for i := 0; i < n; i++ {
		key := internal.EncodeInternalKey([]byte(fmt.Sprintf("key-%08d", i)), uint64(i+1), internal.RecordTypeValue)
		val := []byte(fmt.Sprintf("val-%08d-payload-data", i))
		if err := builder.Add(key, val); err != nil {
			t.Fatalf("Add at %d: %v", i, err)
		}
	}

	if err := builder.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify lookups with Iterator.
	lru := cache.NewLRUCache(8 * 1024 * 1024)
	it, err := NewIterator(path, lru)
	if err != nil {
		t.Fatalf("NewIterator: %v", err)
	}

	// 1. Spot check random seeks.
	for _, idx := range []int{0, 1, n / 2, n - 2, n - 1} {
		targetKey := internal.EncodeInternalKey([]byte(fmt.Sprintf("key-%08d", idx)), uint64(idx+1), internal.RecordTypeValue)
		it.Seek(targetKey)
		if !it.Valid() {
			t.Fatalf("Seek failed for entry %d", idx)
		}
		if !bytes.Equal(it.Key(), targetKey) {
			t.Fatalf("Seek mismatch at index %d", idx)
		}
		expectedVal := []byte(fmt.Sprintf("val-%08d-payload-data", idx))
		if !bytes.Equal(it.Value(), expectedVal) {
			t.Fatalf("Value mismatch at index %d", idx)
		}
	}

	// 2. Sequential full scan.
	it.SeekToFirst()
	count := 0
	prevKey := []byte(nil)
	cmp := internal.Comparator{}

	for it.Valid() {
		curKey := it.Key()
		if prevKey != nil && cmp.Compare(curKey, prevKey) <= 0 {
			t.Fatalf("sort order violation at entry %d", count)
		}
		prevKey = make([]byte, len(curKey))
		copy(prevKey, curKey)
		count++
		it.Next()
	}

	if count != n {
		t.Fatalf("scan counted %d entries, expected %d", count, n)
	}
}

// TestSSTableSingleEntry tests building and reading an SSTable with exactly 1 entry.
func TestSSTableSingleEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "single.sst")

	builder, err := NewBuilder(path)
	if err != nil {
		t.Fatal(err)
	}

	key := internal.EncodeInternalKey([]byte("sole_key"), 1, internal.RecordTypeValue)
	val := []byte("sole_val")

	if err := builder.Add(key, val); err != nil {
		t.Fatal(err)
	}

	if err := builder.Close(); err != nil {
		t.Fatal(err)
	}

	lru := cache.NewLRUCache(1024 * 1024)
	it, err := NewIterator(path, lru)
	if err != nil {
		t.Fatal(err)
	}

	it.SeekToFirst()
	if !it.Valid() {
		t.Fatal("iterator on single-entry table should be valid")
	}
	if !bytes.Equal(it.Key(), key) || !bytes.Equal(it.Value(), val) {
		t.Fatal("single entry content mismatch")
	}

	it.Next()
	if it.Valid() {
		t.Fatal("iterator should be invalid after Next on single-entry table")
	}
}

// TestBloomFilterFalsePositiveRate inserts 100,000 keys into a BloomFilter
// and checks 100,000 non-existent keys to calculate the false positive rate.
// With bitsPerKey = 10, the expected false positive rate is ~1%.
func TestBloomFilterFalsePositiveRate(t *testing.T) {
	filterPolicy := NewBloomFilter(10)

	n := 100_000
	insertedKeys := make([][]byte, n)
	for i := 0; i < n; i++ {
		insertedKeys[i] = []byte(fmt.Sprintf("inserted-key-%08d", i))
	}

	filter := filterPolicy.CreateFilter(insertedKeys)

	// Verify 100% of inserted keys return true (no false negatives).
	for i := 0; i < n; i++ {
		if !filterPolicy.KeyMayMatch(insertedKeys[i], filter) {
			t.Fatalf("false negative for key %s", insertedKeys[i])
		}
	}

	// Probe 100,000 keys that were NOT inserted.
	falsePositives := 0
	probeCount := 100_000
	for i := 0; i < probeCount; i++ {
		probeKey := []byte(fmt.Sprintf("absent-key-%08d", i))
		if filterPolicy.KeyMayMatch(probeKey, filter) {
			falsePositives++
		}
	}

	fpRate := float64(falsePositives) / float64(probeCount)
	t.Logf("Bloom Filter FP count: %d / %d (Rate: %.4f%%)", falsePositives, probeCount, fpRate*100)

	// FP rate for 10 bits/key is mathematically ~1%. We set a safety limit of 3%.
	if fpRate > 0.03 {
		t.Fatalf("false positive rate too high: %.4f%% (expected <= 3%%)", fpRate*100)
	}
}

// TestSSTableCorruptedBlock flips bytes inside an SSTable file and verifies
// that reading corrupted data handles errors cleanly without crashing.
func TestSSTableCorruptedBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "corrupt.sst")

	builder, err := NewBuilder(path)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 500; i++ {
		k := internal.EncodeInternalKey([]byte(fmt.Sprintf("key-%04d", i)), uint64(i+1), internal.RecordTypeValue)
		v := []byte(fmt.Sprintf("val-%04d", i))
		builder.Add(k, v)
	}
	if err := builder.Close(); err != nil {
		t.Fatal(err)
	}

	// Read raw SSTable file and corrupt bytes in the data block region.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	corrupted := make([]byte, len(data))
	copy(corrupted, data)
	if len(corrupted) > 100 {
		corrupted[100] ^= 0xFF
		corrupted[101] ^= 0xFF
	}

	corruptPath := filepath.Join(dir, "corrupt_damaged.sst")
	if err := os.WriteFile(corruptPath, corrupted, 0600); err != nil {
		t.Fatal(err)
	}

	// Attempting to read from corrupted SSTable iterator should handle error gracefully.
	lru := cache.NewLRUCache(1024 * 1024)
	it, err := NewIterator(corruptPath, lru)
	if err != nil {
		return
	}

	it.SeekToFirst()
	for it.Valid() {
		it.Next()
	}
	t.Logf("Corrupted SSTable scan completed gracefully")
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkSSTableBuild(b *testing.B) {
	dir := b.TempDir()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		path := filepath.Join(dir, fmt.Sprintf("bench_%d.sst", i))
		builder, err := NewBuilder(path)
		if err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 1000; j++ {
			k := internal.EncodeInternalKey([]byte(fmt.Sprintf("key-%06d", j)), uint64(j+1), internal.RecordTypeValue)
			v := []byte("bench-value-payload")
			builder.Add(k, v)
		}
		builder.Close()
	}
}

func BenchmarkSSTableSeek(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "seek_bench.sst")

	builder, err := NewBuilder(path)
	if err != nil {
		b.Fatal(err)
	}

	n := 50_000
	for i := 0; i < n; i++ {
		k := internal.EncodeInternalKey([]byte(fmt.Sprintf("key-%08d", i)), uint64(i+1), internal.RecordTypeValue)
		v := []byte("bench-value-payload")
		builder.Add(k, v)
	}
	builder.Close()

	lru := cache.NewLRUCache(16 * 1024 * 1024)
	it, err := NewIterator(path, lru)
	if err != nil {
		b.Fatal(err)
	}

	rng := rand.New(rand.NewSource(42))

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := rng.Intn(n)
		target := internal.EncodeInternalKey([]byte(fmt.Sprintf("key-%08d", idx)), uint64(idx+1), internal.RecordTypeValue)
		it.Seek(target)
	}
}
