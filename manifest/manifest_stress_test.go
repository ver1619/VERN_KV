package manifest

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 4: Manifest & Atomic Rewrite Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestManifestRewriteAtomicity verifies that Rewrite() atomically creates MANIFEST
// via MANIFEST.tmp and leaves no orphaned .tmp files behind.
func TestManifestRewriteAtomicity(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "MANIFEST")

	records := []Record{
		{
			Type: RecordTypeAddSSTable,
			Data: AddSSTable{
				FileNum:     1,
				Level:       0,
				SmallestSeq: 1,
				LargestSeq:  10,
				SmallestKey: []byte("a"),
				LargestKey:  []byte("z"),
				FileSize:    1024,
			},
		},
		{
			Type: RecordTypeSetWALCutoff,
			Data: SetWALCutoff{Seq: 10},
		},
	}

	if err := Rewrite(manifestPath, records); err != nil {
		t.Fatalf("Rewrite failed: %v", err)
	}

	// Verify MANIFEST exists.
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		t.Fatal("MANIFEST file does not exist after Rewrite")
	}

	// Verify MANIFEST.tmp does NOT exist.
	tmpPath := manifestPath + ".tmp"
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatal("MANIFEST.tmp was not cleaned up after atomic rename")
	}
}

// TestManifestRewriteContentIntegrity writes 100 SSTable records + WAL Cutoff
// via Rewrite(), then decodes the file byte-by-byte to verify 100% field precision.
func TestManifestRewriteContentIntegrity(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "MANIFEST")

	n := 100
	records := make([]Record, 0, n+1)

	for i := 1; i <= n; i++ {
		records = append(records, Record{
			Type: RecordTypeAddSSTable,
			Data: AddSSTable{
				FileNum:     uint64(i),
				Level:       uint32(i % 7),
				SmallestSeq: uint64(i * 10),
				LargestSeq:  uint64(i*10 + 9),
				SmallestKey: []byte(fmt.Sprintf("key-%06d-start", i)),
				LargestKey:  []byte(fmt.Sprintf("key-%06d-end", i)),
				FileSize:    int64(i * 512),
			},
		})
	}
	records = append(records, Record{
		Type: RecordTypeSetWALCutoff,
		Data: SetWALCutoff{Seq: 999},
	})

	if err := Rewrite(manifestPath, records); err != nil {
		t.Fatalf("Rewrite failed: %v", err)
	}

	// Read and decode all records from the generated file.
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}

	offset := 0
	decodedRecords := make([]Record, 0, len(records))

	for offset < len(raw) {
		rec, consumed, err := DecodeRecord(raw[offset:])
		if err != nil {
			t.Fatalf("DecodeRecord at offset %d failed: %v", offset, err)
		}
		decodedRecords = append(decodedRecords, rec)
		offset += consumed
	}

	if len(decodedRecords) != len(records) {
		t.Fatalf("expected %d records decoded, got %d", len(records), len(decodedRecords))
	}

	// Verify first 100 AddSSTable records.
	for i := 0; i < n; i++ {
		orig := records[i].Data.(AddSSTable)
		dec := decodedRecords[i].Data.(AddSSTable)

		if orig.FileNum != dec.FileNum || orig.Level != dec.Level ||
			orig.SmallestSeq != dec.SmallestSeq || orig.LargestSeq != dec.LargestSeq ||
			orig.FileSize != dec.FileSize ||
			!bytes.Equal(orig.SmallestKey, dec.SmallestKey) ||
			!bytes.Equal(orig.LargestKey, dec.LargestKey) {
			t.Fatalf("record %d mismatch: orig=%+v dec=%+v", i, orig, dec)
		}
	}

	// Verify final SetWALCutoff record.
	lastDec := decodedRecords[n].Data.(SetWALCutoff)
	if lastDec.Seq != 999 {
		t.Fatalf("expected WAL cutoff 999, got %d", lastDec.Seq)
	}
}

// TestManifestLargeState tests rewriting a manifest with 1,000 SSTables across 7 levels.
func TestManifestLargeState(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "MANIFEST")

	n := 1000
	records := make([]Record, 0, n)

	for i := 1; i <= n; i++ {
		records = append(records, Record{
			Type: RecordTypeAddSSTable,
			Data: AddSSTable{
				FileNum:     uint64(i),
				Level:       uint32(i % 7),
				SmallestSeq: uint64(i),
				LargestSeq:  uint64(i + 10),
				SmallestKey: []byte(fmt.Sprintf("k-%06d", i)),
				LargestKey:  []byte(fmt.Sprintf("k-%06d-z", i)),
				FileSize:    2048,
			},
		})
	}

	if err := Rewrite(manifestPath, records); err != nil {
		t.Fatalf("Rewrite failed for large state: %v", err)
	}

	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}

	offset := 0
	count := 0
	for offset < len(raw) {
		_, consumed, err := DecodeRecord(raw[offset:])
		if err != nil {
			t.Fatalf("Decode failed at record %d: %v", count, err)
		}
		count++
		offset += consumed
	}

	if count != n {
		t.Fatalf("expected %d records decoded, got %d", n, count)
	}
}

// TestManifestCorruptedRecord verifies that DecodeRecord rejects records with bad CRC.
func TestManifestCorruptedRecord(t *testing.T) {
	rec := Record{
		Type: RecordTypeAddSSTable,
		Data: AddSSTable{
			FileNum:     42,
			Level:       1,
			SmallestSeq: 10,
			LargestSeq:  20,
			SmallestKey: []byte("start"),
			LargestKey:  []byte("end"),
			FileSize:    4096,
		},
	}

	raw, err := EncodeRecord(rec)
	if err != nil {
		t.Fatal(err)
	}

	// Valid decode check
	_, _, err = DecodeRecord(raw)
	if err != nil {
		t.Fatalf("valid decode failed: %v", err)
	}

	// Flip a byte in the CRC
	corrupted := make([]byte, len(raw))
	copy(corrupted, raw)
	corrupted[0] ^= 0xFF

	_, _, err = DecodeRecord(corrupted)
	if err == nil {
		t.Fatal("expected error on corrupted CRC, got nil")
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkManifestRewrite(b *testing.B) {
	dir := b.TempDir()
	manifestPath := filepath.Join(dir, "MANIFEST")

	n := 1000
	records := make([]Record, 0, n)
	for i := 1; i <= n; i++ {
		records = append(records, Record{
			Type: RecordTypeAddSSTable,
			Data: AddSSTable{
				FileNum:     uint64(i),
				Level:       uint32(i % 7),
				SmallestSeq: uint64(i),
				LargestSeq:  uint64(i + 5),
				SmallestKey: []byte(fmt.Sprintf("key-%06d", i)),
				LargestKey:  []byte(fmt.Sprintf("key-%06d-end", i)),
				FileSize:    4096,
			},
		})
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := Rewrite(manifestPath, records); err != nil {
			b.Fatal(err)
		}
	}
}
