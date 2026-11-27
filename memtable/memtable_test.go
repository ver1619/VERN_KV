package memtable

import (
	"testing"

	"github.com/ver1619/VERN_KV/internal"
)

func TestMemtableInsertAndSize(t *testing.T) {
	mt := New()

	if mt.Size() != 0 {
		t.Fatalf("expected empty memtable")
	}

	k1 := internal.EncodeInternalKey([]byte("a"), 1, internal.RecordTypeValue)
	mt.Insert(k1, []byte("1"))

	if mt.Size() != 1 {
		t.Fatalf("expected size 1")
	}
}

func TestMemtableOrderingByUserKey(t *testing.T) {
	mt := New()

	kb := internal.EncodeInternalKey([]byte("b"), 1, internal.RecordTypeValue)
	ka := internal.EncodeInternalKey([]byte("a"), 1, internal.RecordTypeValue)

	mt.Insert(kb, []byte("b"))
	mt.Insert(ka, []byte("a"))

	it := mt.Iterator()
	it.SeekToFirst()
	if string(it.Key()[:1]) != "a" {
		t.Fatalf("expected key 'a' first")
	}
}

func TestMemtableOrderingBySequenceDesc(t *testing.T) {
	mt := New()

	k1 := internal.EncodeInternalKey([]byte("a"), 1, internal.RecordTypeValue)
	k2 := internal.EncodeInternalKey([]byte("a"), 2, internal.RecordTypeValue)

	mt.Insert(k1, []byte("old"))
	mt.Insert(k2, []byte("new"))

	it := mt.Iterator()
	it.SeekToFirst()
	seq, _, _ := internal.ExtractTrailer(it.Key())
	if seq != 2 {
		t.Fatalf("expected newer sequence first")
	}
}

func TestMemtableStoresTombstone(t *testing.T) {
	mt := New()

	put := internal.EncodeInternalKey([]byte("x"), 1, internal.RecordTypeValue)
	del := internal.EncodeInternalKey([]byte("x"), 2, internal.RecordTypeTombstone)

	mt.Insert(put, []byte("v"))
	mt.Insert(del, nil)

	if mt.Size() != 2 {
		t.Fatalf("expected both value and tombstone stored")
	}
}

func TestConcurrentLockFreeReads(t *testing.T) {
	mt := New()
	const numKeys = 1000

	// Seed initial data
	for i := 0; i < numKeys; i++ {
		k := internal.EncodeInternalKey([]byte(string(rune(i))), uint64(i+1), internal.RecordTypeValue)
		mt.Insert(k, []byte("init"))
	}

	done := make(chan bool)

	// Writer goroutine mutating keys concurrently
	go func() {
		for i := 0; i < 5000; i++ {
			k := internal.EncodeInternalKey([]byte(string(rune(i%numKeys))), uint64(i+numKeys), internal.RecordTypeValue)
			mt.Insert(k, []byte("updated"))
		}
		done <- true
	}()

	// 10 Concurrent reader goroutines performing lock-free reads
	for r := 0; r < 10; r++ {
		go func(readerID int) {
			for i := 0; i < 5000; i++ {
				targetKey := internal.EncodeInternalKey([]byte(string(rune(i%numKeys))), uint64(i+numKeys), internal.RecordTypeValue)
				mt.Get(targetKey)
			}
			done <- true
		}(r)
	}

	for i := 0; i < 11; i++ {
		<-done
	}
}
