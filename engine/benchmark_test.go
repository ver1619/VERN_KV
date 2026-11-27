package engine

import (
	"fmt"
	"math/rand"
	"testing"
)

func BenchmarkPut(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false // for raw throughput test
	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := []byte(fmt.Sprintf("key-%010d", i))
		val := []byte(fmt.Sprintf("val-%010d", i))
		db.Put(key, val)
	}
}

func BenchmarkGet(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	// Pre-fill
	n := 100000
	for i := 0; i < n; i++ {
		key := []byte(fmt.Sprintf("key-%010d", i))
		val := []byte(fmt.Sprintf("val-%010d", i))
		db.Put(key, val)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := rand.Intn(n)
		key := []byte(fmt.Sprintf("key-%010d", idx))
		_, err := db.Get(key)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPutSync(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = true // test durability overhead
	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := []byte(fmt.Sprintf("key-%010d", i))
		val := []byte(fmt.Sprintf("val-%010d", i))
		db.Put(key, val)
	}
}

func BenchmarkGroupCommitParallelSync(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = true
	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := []byte(fmt.Sprintf("p-%d", i))
			val := []byte("group-commit-payload-value")
			if err := db.Put(key, val); err != nil {
				b.Error(err)
				return
			}
			i++
		}
	})
}

func BenchmarkGetSSTableCached(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	const n = 20000
	for i := 0; i < n; i++ {
		key := []byte(fmt.Sprintf("sst-%08d", i))
		val := []byte("cached-sstable-value-payload")
		if err := db.Put(key, val); err != nil {
			b.Fatal(err)
		}
	}
	db.freezeMemtable()
	db.MaybeScheduleFlush()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx := i % n
		key := []byte(fmt.Sprintf("sst-%08d", idx))
		if _, err := db.Get(key); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBatchPut100(b *testing.B) {
	dir := b.TempDir()
	opts := DefaultConfig()
	opts.SyncWrites = false
	db, err := Open(dir, opts)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wb := NewWriteBatch()
		for j := 0; j < 100; j++ {
			wb.Put([]byte(fmt.Sprintf("bk-%06d-%02d", i, j)), []byte("batch-payload-value"))
		}
		if err := db.CommitBatch(wb); err != nil {
			b.Fatal(err)
		}
	}
}
