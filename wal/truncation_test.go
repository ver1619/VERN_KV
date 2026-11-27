package wal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWALTruncation(t *testing.T) {
	dir := t.TempDir()

	// Create two WAL segments
	w1, _ := OpenSegment(filepath.Join(dir, "wal_000001.log"))
	w2, _ := OpenSegment(filepath.Join(dir, "wal_000002.log"))

	w1.Append(mustEncode(1))
	w1.Append(mustEncode(2))
	w1.Sync()
	w1.Close()

	w2.Append(mustEncode(3))
	w2.Sync()
	w2.Close()

	// Truncate with cutoff = 2
	if err := Truncate(dir, 2); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(dir, "wal_000001.log")); err == nil {
		t.Fatalf("expected first segment to be deleted")
	}

	if _, err := os.Stat(filepath.Join(dir, "wal_000002.log")); err != nil {
		t.Fatalf("expected second segment to remain")
	}
}

// helper
func mustEncode(seq uint64) []byte {
	b, err := EncodeRecord(Batch{
		SeqStart: seq,
		Records: []LogicalRecord{
			{Key: []byte("k"), Value: []byte("v"), Type: LogicalTypePut},
		},
	})
	if err != nil {
		panic(err)
	}
	return b
}

func TestWALMethodTruncateCleansHandlesAndStats(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWAL(dir, 40, false) // one ~37B record fits per segment; next append rotates
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	for seq := uint64(1); seq <= 3; seq++ {
		if err := w.Append(Batch{
			SeqStart: seq,
			Records:  []LogicalRecord{{Key: []byte("k"), Value: []byte("val"), Type: LogicalTypePut}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	if stats := w.Stats(); stats.SegmentCount != 3 {
		t.Fatalf("expected 3 segments before truncate, got %d", stats.SegmentCount)
	}

	if err := w.Truncate(2); err != nil {
		t.Fatalf("w.Truncate failed: %v", err)
	}

	if stats := w.Stats(); stats.SegmentCount != 1 {
		t.Fatalf("expected 1 segment in WAL.Stats() after truncate, got %d", stats.SegmentCount)
	}
	if segs := w.Segments(); len(segs) != 1 {
		t.Fatalf("expected 1 segment in WAL.Segments() after truncate, got %d", len(segs))
	}
}
