package memtable

import (
	"bytes"
	"fmt"
	"math/rand"
	"sync"
	"testing"

	"github.com/ver1619/VERN_KV/internal"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 1: Memtable & SkipList Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestSkiplistStressLargeInsert inserts 100K entries and verifies every single
// one is retrievable and that the iteration order is strictly sorted.
func TestSkiplistStressLargeInsert(t *testing.T) {
	sl := NewSkiplist()
	n := 100_000

	for i := 0; i < n; i++ {
		k := ikey(fmt.Sprintf("key-%08d", i), 1)
		v := []byte(fmt.Sprintf("val-%08d", i))
		sl.Insert(k, v)
	}

	if sl.Size() != n {
		t.Fatalf("expected count %d, got %d", n, sl.Size())
	}

	// Verify every key is retrievable via Seek.
	for i := 0; i < n; i++ {
		target := ikey(fmt.Sprintf("key-%08d", i), 1)
		it := sl.NewIterator()
		it.Seek(target)
		if !it.Valid() {
			t.Fatalf("Seek failed for key-%08d", i)
		}
		if !bytes.Equal(it.Key(), target) {
			t.Fatalf("Seek returned wrong key for key-%08d", i)
		}
		expected := fmt.Sprintf("val-%08d", i)
		if string(it.Value()) != expected {
			t.Fatalf("expected value %s, got %s", expected, it.Value())
		}
	}

	// Verify strict sorted order via full scan.
	it := sl.NewIterator()
	it.SeekToFirst()
	prev := ""
	count := 0
	for it.Valid() {
		cur := string(internal.ExtractUserKey(it.Key()))
		if prev != "" && cur <= prev {
			t.Fatalf("sort violation at entry %d: %q after %q", count, cur, prev)
		}
		prev = cur
		count++
		it.Next()
	}
	if count != n {
		t.Fatalf("expected %d entries in scan, got %d", n, count)
	}
}

// TestSkiplistDuplicateOverwriteStress overwrites the same key 5000 times
// and verifies only the latest value survives and the entry count stays at 1.
func TestSkiplistDuplicateOverwriteStress(t *testing.T) {
	sl := NewSkiplist()
	key := ikey("overwrite-target", 1)
	iterations := 5000

	for i := 0; i < iterations; i++ {
		sl.Insert(key, []byte(fmt.Sprintf("version-%d", i)))
	}

	// Count must remain 1 since it's the same internal key.
	if sl.Size() != 1 {
		t.Fatalf("expected count 1 after %d overwrites, got %d", iterations, sl.Size())
	}

	// Value must be the latest version.
	it := sl.NewIterator()
	it.Seek(key)
	if !it.Valid() {
		t.Fatal("key not found after overwrites")
	}
	expected := fmt.Sprintf("version-%d", iterations-1)
	if string(it.Value()) != expected {
		t.Fatalf("expected %s, got %s", expected, it.Value())
	}
}

// TestSkiplistIteratorBoundary tests Seek behavior at boundaries:
// seeking before the first key, between keys, after the last key,
// and to exact matches.
func TestSkiplistIteratorBoundary(t *testing.T) {
	sl := NewSkiplist()

	// Insert keys: b, d, f, h
	for _, k := range []string{"b", "d", "f", "h"} {
		sl.Insert(ikey(k, 1), []byte(k+"-val"))
	}

	tests := []struct {
		name       string
		seekKey    string
		wantValid  bool
		wantUserKey string
	}{
		{"before first", "a", true, "b"},       // a < b, should land on b
		{"exact first", "b", true, "b"},         // exact match
		{"between b and d", "c", true, "d"},     // c < d, should land on d
		{"exact middle", "d", true, "d"},        // exact match
		{"between f and h", "g", true, "h"},     // g < h, should land on h
		{"exact last", "h", true, "h"},          // exact match
		{"after last", "z", false, ""},          // z > h, should be invalid
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			it := sl.NewIterator()
			it.Seek(ikey(tc.seekKey, 1))

			if it.Valid() != tc.wantValid {
				t.Fatalf("Seek(%q): Valid()=%v, want %v", tc.seekKey, it.Valid(), tc.wantValid)
			}
			if tc.wantValid {
				got := string(internal.ExtractUserKey(it.Key()))
				if got != tc.wantUserKey {
					t.Fatalf("Seek(%q): got user key %q, want %q", tc.seekKey, got, tc.wantUserKey)
				}
			}
		})
	}
}

// TestSkiplistConcurrentReadsWhileWriting runs 1 writer goroutine inserting 50K
// entries while 10 reader goroutines continuously seek and iterate.
// This test must pass with -race.
func TestSkiplistConcurrentReadsWhileWriting(t *testing.T) {
	sl := NewSkiplist()
	var wg sync.WaitGroup
	n := 50_000

	// Writer.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			k := ikey(fmt.Sprintf("conc-%08d", i), 1)
			sl.Insert(k, []byte(fmt.Sprintf("v-%d", i)))
		}
	}()

	// 10 readers performing seeks and scans simultaneously.
	for r := 0; r < 10; r++ {
		wg.Add(1)
		go func(rid int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(rid)))
			for i := 0; i < 5000; i++ {
				idx := rng.Intn(n)
				target := ikey(fmt.Sprintf("conc-%08d", idx), 1)
				it := sl.NewIterator()
				it.Seek(target)
				// We don't assert found because the writer may not have inserted it yet.
				// The point is no panic, no race, no crash.
			}
		}(r)
	}

	wg.Wait()

	// After completion, verify all keys exist.
	for i := 0; i < n; i++ {
		target := ikey(fmt.Sprintf("conc-%08d", i), 1)
		it := sl.NewIterator()
		it.Seek(target)
		if !it.Valid() || !bytes.Equal(it.Key(), target) {
			t.Fatalf("key conc-%08d missing after concurrent insert", i)
		}
	}
}

// TestMemtableConcurrentInsertAndGet runs concurrent writers and readers on
// the Memtable (which wraps the SkipList with a mutex). Must pass with -race.
func TestMemtableConcurrentInsertAndGet(t *testing.T) {
	mt := New()
	var wg sync.WaitGroup
	writers := 10
	keysPerWriter := 5000

	// Multiple concurrent writers.
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for i := 0; i < keysPerWriter; i++ {
				k := internal.EncodeInternalKey(
					[]byte(fmt.Sprintf("w%d-k%05d", wid, i)),
					uint64(i+1),
					internal.RecordTypeValue,
				)
				mt.Insert(k, []byte(fmt.Sprintf("w%d-v%05d", wid, i)))
			}
		}(w)
	}

	// Concurrent readers.
	for r := 0; r < 20; r++ {
		wg.Add(1)
		go func(rid int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(rid)))
			for i := 0; i < 2000; i++ {
				wid := rng.Intn(writers)
				kid := rng.Intn(keysPerWriter)
				k := internal.EncodeInternalKey(
					[]byte(fmt.Sprintf("w%d-k%05d", wid, kid)),
					uint64(kid+1),
					internal.RecordTypeValue,
				)
				mt.Get(k) // May or may not find — just no panics.
			}
		}(r)
	}

	wg.Wait()

	// Verify total: writers * keysPerWriter unique keys.
	expected := writers * keysPerWriter
	if mt.Size() != expected {
		t.Fatalf("expected %d entries, got %d", expected, mt.Size())
	}
}

// TestSkiplistApproximateSizeAccuracy verifies that ApproximateSize tracks
// memory usage correctly across insertions and overwrites.
func TestSkiplistApproximateSizeAccuracy(t *testing.T) {
	sl := NewSkiplist()

	key := ikey("sizekey", 1)
	val := []byte("12345") // 5 bytes

	sl.Insert(key, val)
	sizeAfterInsert := sl.ApproximateSize()

	// Overwrite with a larger value.
	bigVal := []byte("12345678901234567890") // 20 bytes
	sl.Insert(key, bigVal)
	sizeAfterOverwrite := sl.ApproximateSize()

	// Size should have grown by the difference (20 - 5 = 15 bytes).
	diff := sizeAfterOverwrite - sizeAfterInsert
	if diff != 15 {
		t.Fatalf("expected size increase of 15 bytes on overwrite, got %d", diff)
	}
}

// TestSkiplistIteratorNextAfterExhaustion verifies that calling Next() on an
// exhausted iterator doesn't panic and remains invalid.
func TestSkiplistIteratorNextAfterExhaustion(t *testing.T) {
	sl := NewSkiplist()
	sl.Insert(ikey("only", 1), []byte("val"))

	it := sl.NewIterator()
	it.SeekToFirst()
	if !it.Valid() {
		t.Fatal("expected valid")
	}
	it.Next()
	if it.Valid() {
		t.Fatal("expected invalid after exhaustion")
	}
	// Calling Next on invalid must not panic.
	it.Next()
	it.Next()
	if it.Valid() {
		t.Fatal("still expected invalid")
	}
	// Key and Value must return nil.
	if it.Key() != nil {
		t.Fatal("expected nil Key on invalid iterator")
	}
	if it.Value() != nil {
		t.Fatal("expected nil Value on invalid iterator")
	}
}

// TestSkiplistReverseInsertionOrder inserts keys in descending order and
// verifies the skiplist still maintains ascending sorted order.
func TestSkiplistReverseInsertionOrder(t *testing.T) {
	sl := NewSkiplist()
	n := 10_000

	for i := n - 1; i >= 0; i-- {
		k := ikey(fmt.Sprintf("rev-%06d", i), 1)
		sl.Insert(k, []byte(fmt.Sprintf("v%d", i)))
	}

	it := sl.NewIterator()
	it.SeekToFirst()
	prev := ""
	count := 0
	for it.Valid() {
		cur := string(internal.ExtractUserKey(it.Key()))
		if prev != "" && cur <= prev {
			t.Fatalf("sort violation at %d: %q after %q", count, cur, prev)
		}
		prev = cur
		count++
		it.Next()
	}
	if count != n {
		t.Fatalf("expected %d, got %d", n, count)
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkSkiplistInsert(b *testing.B) {
	sl := NewSkiplist()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := ikey(fmt.Sprintf("bench-%010d", i), 1)
		sl.Insert(k, []byte("value"))
	}
}

func BenchmarkSkiplistSeek(b *testing.B) {
	sl := NewSkiplist()
	n := 100_000
	for i := 0; i < n; i++ {
		k := ikey(fmt.Sprintf("bench-%010d", i), 1)
		sl.Insert(k, []byte("value"))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % n
		target := ikey(fmt.Sprintf("bench-%010d", idx), 1)
		it := sl.NewIterator()
		it.Seek(target)
	}
}

func BenchmarkSkiplistIterateFull(b *testing.B) {
	sl := NewSkiplist()
	n := 100_000
	for i := 0; i < n; i++ {
		k := ikey(fmt.Sprintf("bench-%010d", i), 1)
		sl.Insert(k, []byte("value"))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		it := sl.NewIterator()
		it.SeekToFirst()
		for it.Valid() {
			it.Next()
		}
	}
}

func BenchmarkMemtableInsert(b *testing.B) {
	mt := New()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := internal.EncodeInternalKey(
			[]byte(fmt.Sprintf("bench-%010d", i)),
			uint64(i+1),
			internal.RecordTypeValue,
		)
		mt.Insert(k, []byte("value"))
	}
}

func BenchmarkMemtableGet(b *testing.B) {
	mt := New()
	n := 100_000
	for i := 0; i < n; i++ {
		k := internal.EncodeInternalKey(
			[]byte(fmt.Sprintf("bench-%010d", i)),
			uint64(i+1),
			internal.RecordTypeValue,
		)
		mt.Insert(k, []byte("value"))
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % n
		target := internal.EncodeInternalKey(
			[]byte(fmt.Sprintf("bench-%010d", idx)),
			uint64(idx+1),
			internal.RecordTypeValue,
		)
		mt.Get(target)
	}
}
