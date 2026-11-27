package wal

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// ──────────────────────────────────────────────────────────────────────────────
// Phase 2: WAL Stress Tests
// ──────────────────────────────────────────────────────────────────────────────

// TestWALLargeBatch writes a batch with 1000 records and verifies complete
// replay by reading the segment file back and decoding all records.
func TestWALLargeBatch(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWAL(dir, 64*1024*1024, false)
	if err != nil {
		t.Fatal(err)
	}

	// Build a batch with 1000 records.
	records := make([]LogicalRecord, 1000)
	for i := range records {
		records[i] = LogicalRecord{
			Key:   []byte(fmt.Sprintf("key-%06d", i)),
			Value: []byte(fmt.Sprintf("val-%06d-padding-to-make-it-bigger", i)),
			Type:  LogicalTypePut,
		}
	}

	batch := Batch{SeqStart: 1, Records: records}
	if err := w.Append(batch); err != nil {
		t.Fatalf("Append large batch: %v", err)
	}
	w.Close()

	// Read back and decode.
	segments := listSegmentFiles(t, dir)
	if len(segments) == 0 {
		t.Fatal("expected at least 1 segment file")
	}

	totalRecords := 0
	for _, path := range segments {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		offset := 0
		for offset < len(data) {
			b, n, err := DecodeRecord(data[offset:])
			if err != nil {
				t.Fatalf("DecodeRecord at offset %d: %v", offset, err)
			}
			totalRecords += len(b.Records)
			offset += n
		}
	}

	if totalRecords != 1000 {
		t.Fatalf("expected 1000 records, decoded %d", totalRecords)
	}
}

// TestWALSegmentRotationStress fills many segments by writing batches that
// exceed the segment size limit, then verifies all data can be replayed
// across segment boundaries.
func TestWALSegmentRotationStress(t *testing.T) {
	dir := t.TempDir()
	// Very small segment size to force many rotations.
	w, err := OpenWAL(dir, 256, false)
	if err != nil {
		t.Fatal(err)
	}

	totalBatches := 200
	for i := 0; i < totalBatches; i++ {
		batch := Batch{
			SeqStart: uint64(i * 2),
			Records: []LogicalRecord{
				{Key: []byte(fmt.Sprintf("k%d", i)), Value: []byte(fmt.Sprintf("v%d", i)), Type: LogicalTypePut},
				{Key: []byte(fmt.Sprintf("k%d-b", i)), Value: []byte(fmt.Sprintf("v%d-b", i)), Type: LogicalTypePut},
			},
		}
		if err := w.Append(batch); err != nil {
			t.Fatalf("Append batch %d: %v", i, err)
		}
	}
	w.Close()

	// Verify multiple segments were created.
	segments := listSegmentFiles(t, dir)
	if len(segments) < 5 {
		t.Fatalf("expected many segments from rotation, got %d", len(segments))
	}

	// Replay all segments and count records.
	totalRecords := 0
	for _, path := range segments {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		offset := 0
		for offset < len(data) {
			b, n, err := DecodeRecord(data[offset:])
			if err != nil {
				break // partial/corrupt tail
			}
			totalRecords += len(b.Records)
			offset += n
		}
	}

	if totalRecords != totalBatches*2 {
		t.Fatalf("expected %d records across segments, got %d", totalBatches*2, totalRecords)
	}
}

// TestWALCorruptedCRC manually corrupts the CRC of a written record and
// verifies DecodeRecord returns an error gracefully.
func TestWALCorruptedCRC(t *testing.T) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("hello"), Value: []byte("world"), Type: LogicalTypePut},
		},
	}

	encoded, err := EncodeRecord(batch)
	if err != nil {
		t.Fatal(err)
	}

	// Verify it decodes cleanly first.
	_, _, err = DecodeRecord(encoded)
	if err != nil {
		t.Fatalf("clean decode failed: %v", err)
	}

	// Corrupt the CRC (first 4 bytes).
	corrupted := make([]byte, len(encoded))
	copy(corrupted, encoded)
	corrupted[0] ^= 0xFF
	corrupted[1] ^= 0xFF

	_, _, err = DecodeRecord(corrupted)
	if err == nil {
		t.Fatal("expected error on CRC corruption, got nil")
	}
}

// TestWALCorruptedPayload corrupts a byte in the middle of the payload
// (after header) and verifies CRC check catches it.
func TestWALCorruptedPayload(t *testing.T) {
	batch := Batch{
		SeqStart: 42,
		Records: []LogicalRecord{
			{Key: []byte("key1"), Value: []byte("value1"), Type: LogicalTypePut},
			{Key: []byte("key2"), Value: []byte("value2"), Type: LogicalTypePut},
		},
	}

	encoded, err := EncodeRecord(batch)
	if err != nil {
		t.Fatal(err)
	}

	// Flip a bit deep in the payload area.
	corrupted := make([]byte, len(encoded))
	copy(corrupted, encoded)
	if len(corrupted) > 30 {
		corrupted[30] ^= 0x42
	}

	_, _, err = DecodeRecord(corrupted)
	if err == nil {
		t.Fatal("expected CRC error on payload corruption, got nil")
	}
}

// TestWALTruncatedRecord simulates a partial write by slicing off the tail
// of a valid record. DecodeRecord should return an error.
func TestWALTruncatedRecord(t *testing.T) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("trunctest"), Value: []byte("data"), Type: LogicalTypePut},
		},
	}

	encoded, err := EncodeRecord(batch)
	if err != nil {
		t.Fatal(err)
	}

	// Try various truncation points.
	truncPoints := []int{4, 8, 16, len(encoded) / 2, len(encoded) - 1}
	for _, point := range truncPoints {
		if point >= len(encoded) {
			continue
		}
		truncated := encoded[:point]
		_, _, err := DecodeRecord(truncated)
		if err == nil {
			t.Fatalf("expected error for truncation at %d bytes, got nil", point)
		}
	}
}

// TestWALMultipleBatchReplay writes many individual batches to a WAL,
// closes it, reopens, reads back, and verifies all batches are intact
// with correct sequence numbers.
func TestWALMultipleBatchReplay(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWAL(dir, 64*1024*1024, true)
	if err != nil {
		t.Fatal(err)
	}

	numBatches := 500
	for i := 0; i < numBatches; i++ {
		batch := Batch{
			SeqStart: uint64(i * 10),
			Records: []LogicalRecord{
				{Key: []byte(fmt.Sprintf("batch%d-key", i)), Value: []byte(fmt.Sprintf("batch%d-val", i)), Type: LogicalTypePut},
			},
		}
		if err := w.Append(batch); err != nil {
			t.Fatalf("Append batch %d: %v", i, err)
		}
	}
	w.Close()

	// Reopen and replay.
	w2, err := OpenWAL(dir, 64*1024*1024, true)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()

	segments := listSegmentFiles(t, dir)
	batchCount := 0
	for _, path := range segments {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		offset := 0
		for offset < len(data) {
			b, n, err := DecodeRecord(data[offset:])
			if err != nil {
				break
			}
			// Verify sequence number.
			expectedSeq := uint64(batchCount * 10)
			if b.SeqStart != expectedSeq {
				t.Fatalf("batch %d: expected SeqStart %d, got %d", batchCount, expectedSeq, b.SeqStart)
			}
			batchCount++
			offset += n
		}
	}

	if batchCount != numBatches {
		t.Fatalf("expected %d batches, replayed %d", numBatches, batchCount)
	}
}

// TestWALDeleteRecordType verifies that DELETE records encode and decode
// correctly with zero-length values.
func TestWALDeleteRecordType(t *testing.T) {
	batch := Batch{
		SeqStart: 5,
		Records: []LogicalRecord{
			{Key: []byte("put-key"), Value: []byte("put-val"), Type: LogicalTypePut},
			{Key: []byte("del-key"), Value: nil, Type: LogicalTypeDelete},
		},
	}

	encoded, err := EncodeRecord(batch)
	if err != nil {
		t.Fatal(err)
	}

	decoded, _, err := DecodeRecord(encoded)
	if err != nil {
		t.Fatal(err)
	}

	if len(decoded.Records) != 2 {
		t.Fatalf("expected 2 records, got %d", len(decoded.Records))
	}

	// PUT record.
	r0 := decoded.Records[0]
	if r0.Type != LogicalTypePut || string(r0.Key) != "put-key" || string(r0.Value) != "put-val" {
		t.Fatalf("unexpected PUT record: %+v", r0)
	}

	// DELETE record.
	r1 := decoded.Records[1]
	if r1.Type != LogicalTypeDelete || string(r1.Key) != "del-key" {
		t.Fatalf("unexpected DELETE record: %+v", r1)
	}
	if len(r1.Value) != 0 {
		t.Fatalf("expected empty value for DELETE, got %d bytes", len(r1.Value))
	}
}

// TestWALEmptyBatchRejected verifies that an empty batch is rejected.
func TestWALEmptyBatchRejected(t *testing.T) {
	batch := Batch{SeqStart: 1, Records: []LogicalRecord{}}
	_, err := EncodeRecord(batch)
	if err == nil {
		t.Fatal("expected error for empty batch, got nil")
	}
}

// TestWALEmptyKeyRejected verifies that a record with an empty key is rejected.
func TestWALEmptyKeyRejected(t *testing.T) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte{}, Value: []byte("val"), Type: LogicalTypePut},
		},
	}
	_, err := EncodeRecord(batch)
	if err == nil {
		t.Fatal("expected error for empty key, got nil")
	}
}

// TestWALSequenceOverflowRejected verifies that an overflowing sequence
// number is rejected.
func TestWALSequenceOverflowRejected(t *testing.T) {
	batch := Batch{
		SeqStart: 1 << 56, // Top byte set — should overflow.
		Records: []LogicalRecord{
			{Key: []byte("k"), Value: []byte("v"), Type: LogicalTypePut},
		},
	}
	_, err := EncodeRecord(batch)
	if err == nil {
		t.Fatal("expected error for sequence overflow, got nil")
	}
}

// TestWALStatsAccuracy writes batches and verifies Stats() returns correct
// segment count and non-zero total size.
func TestWALStatsAccuracy(t *testing.T) {
	dir := t.TempDir()
	w, err := OpenWAL(dir, 128, false)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 50; i++ {
		w.Append(Batch{
			SeqStart: uint64(i),
			Records: []LogicalRecord{
				{Key: []byte(fmt.Sprintf("s%d", i)), Value: []byte("val"), Type: LogicalTypePut},
			},
		})
	}

	stats := w.Stats()
	if stats.SegmentCount < 2 {
		t.Fatalf("expected multiple segments, got %d", stats.SegmentCount)
	}
	if stats.TotalSize == 0 {
		t.Fatal("expected non-zero TotalSize")
	}
	if stats.ActiveName == "" {
		t.Fatal("expected non-empty ActiveName")
	}
	w.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// Benchmarks
// ──────────────────────────────────────────────────────────────────────────────

func BenchmarkWALAppendNoSync(b *testing.B) {
	dir := b.TempDir()
	w, err := OpenWAL(dir, 64*1024*1024, false)
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()

	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("bench-key"), Value: []byte("bench-value-padding-for-realism"), Type: LogicalTypePut},
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		batch.SeqStart = uint64(i)
		w.Append(batch)
	}
}

func BenchmarkWALAppendSync(b *testing.B) {
	dir := b.TempDir()
	w, err := OpenWAL(dir, 64*1024*1024, true)
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()

	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("bench-key"), Value: []byte("bench-value-padding-for-realism"), Type: LogicalTypePut},
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		batch.SeqStart = uint64(i)
		w.Append(batch)
	}
}

func BenchmarkWALEncodeRecord(b *testing.B) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("key1"), Value: []byte("value1"), Type: LogicalTypePut},
			{Key: []byte("key2"), Value: []byte("value2"), Type: LogicalTypePut},
			{Key: []byte("key3"), Value: nil, Type: LogicalTypeDelete},
		},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		EncodeRecord(batch)
	}
}

func BenchmarkWALDecodeRecord(b *testing.B) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("key1"), Value: []byte("value1"), Type: LogicalTypePut},
			{Key: []byte("key2"), Value: []byte("value2"), Type: LogicalTypePut},
			{Key: []byte("key3"), Value: nil, Type: LogicalTypeDelete},
		},
	}
	encoded, _ := EncodeRecord(batch)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		DecodeRecord(encoded)
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// Helpers
// ──────────────────────────────────────────────────────────────────────────────

// listSegmentFiles reads the WAL directory and returns sorted segment paths.
func listSegmentFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range entries {
		if IsWALFile(e.Name()) {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	return paths
}

// TestWALTruncateRemovesOldSegments verifies that Truncate deletes segments
// whose maximum sequence is below the cutoff while preserving the active segment.
func TestWALTruncateRemovesOldSegments(t *testing.T) {
	dir := t.TempDir()
	// Small segments to force rotation.
	w, err := OpenWAL(dir, 64, false)
	if err != nil {
		t.Fatal(err)
	}

	// Write 50 batches, each with seq = i.
	for i := 0; i < 50; i++ {
		w.Append(Batch{
			SeqStart: uint64(i + 1),
			Records: []LogicalRecord{
				{Key: []byte(fmt.Sprintf("tkey%d", i)), Value: []byte("val"), Type: LogicalTypePut},
			},
		})
	}
	w.Close()

	segsBefore := listSegmentFiles(t, dir)
	if len(segsBefore) < 3 {
		t.Fatalf("expected multiple segments before truncation, got %d", len(segsBefore))
	}

	// Truncate with a cutoff that should remove some segments.
	err = Truncate(dir, 25)
	if err != nil {
		t.Fatal(err)
	}

	segsAfter := listSegmentFiles(t, dir)
	if len(segsAfter) >= len(segsBefore) {
		t.Fatalf("expected fewer segments after truncation: before=%d, after=%d", len(segsBefore), len(segsAfter))
	}

	// The active (last) segment must always survive.
	if len(segsAfter) == 0 {
		t.Fatal("truncation deleted all segments — active segment must survive")
	}
}

// TestWALRecordRoundTripLargeValue verifies encode/decode of records with
// large values (simulating real-world payloads).
func TestWALRecordRoundTripLargeValue(t *testing.T) {
	// Create a 1MB value.
	bigValue := make([]byte, 1024*1024)
	for i := range bigValue {
		bigValue[i] = byte(i % 256)
	}

	batch := Batch{
		SeqStart: 99,
		Records: []LogicalRecord{
			{Key: []byte("big-key"), Value: bigValue, Type: LogicalTypePut},
		},
	}

	encoded, err := EncodeRecord(batch)
	if err != nil {
		t.Fatalf("encode large value: %v", err)
	}

	decoded, consumed, err := DecodeRecord(encoded)
	if err != nil {
		t.Fatalf("decode large value: %v", err)
	}
	if consumed != len(encoded) {
		t.Fatalf("consumed %d bytes, expected %d", consumed, len(encoded))
	}
	if len(decoded.Records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(decoded.Records))
	}
	if !bytes.Equal(decoded.Records[0].Value, bigValue) {
		t.Fatal("decoded value does not match original 1MB value")
	}
}

// TestWALRecordCRCDeterministic verifies that encoding the same batch
// twice produces identical bytes (deterministic CRC).
func TestWALRecordCRCDeterministic(t *testing.T) {
	batch := Batch{
		SeqStart: 7,
		Records: []LogicalRecord{
			{Key: []byte("det-key"), Value: []byte("det-val"), Type: LogicalTypePut},
		},
	}

	enc1, _ := EncodeRecord(batch)
	enc2, _ := EncodeRecord(batch)

	if !bytes.Equal(enc1, enc2) {
		t.Fatal("encoding same batch twice produced different bytes")
	}

	// Verify CRC matches.
	crc1 := binary.LittleEndian.Uint32(enc1[0:4])
	crc2 := binary.LittleEndian.Uint32(enc2[0:4])
	if crc1 != crc2 {
		t.Fatalf("CRC mismatch: %d vs %d", crc1, crc2)
	}
}
