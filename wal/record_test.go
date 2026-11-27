package wal

import (
	"bytes"
	"testing"
)

func TestEncodeDecodeRecord(t *testing.T) {
	batch := Batch{
		SeqStart: 100,
		Records: []LogicalRecord{
			{Key: []byte("a"), Value: []byte("1"), Type: logicalTypePut},
			{Key: []byte("b"), Type: logicalTypeDelete},
		},
	}

	raw, err := EncodeRecord(batch)
	if err != nil {
		t.Fatal(err)
	}

	decoded, n, err := DecodeRecord(raw)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(raw) {
		t.Fatalf("length mismatch")
	}

	if decoded.SeqStart != batch.SeqStart {
		t.Fatalf("seq start mismatch")
	}
	if len(decoded.Records) != 2 {
		t.Fatalf("record count mismatch")
	}

	if !bytes.Equal(decoded.Records[0].Value, []byte("1")) {
		t.Fatalf("value mismatch")
	}
}

func TestCRCFailureStopsDecode(t *testing.T) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("x"), Value: []byte("y"), Type: logicalTypePut},
		},
	}

	raw, _ := EncodeRecord(batch)
	raw[len(raw)-1] ^= 0xFF // corrupt

	_, _, err := DecodeRecord(raw)
	if err == nil {
		t.Fatalf("expected CRC failure")
	}
}

func TestPartialRecordFails(t *testing.T) {
	batch := Batch{
		SeqStart: 1,
		Records: []LogicalRecord{
			{Key: []byte("x"), Value: []byte("y"), Type: logicalTypePut},
		},
	}

	raw, _ := EncodeRecord(batch)
	raw = raw[:len(raw)-5]

	_, _, err := DecodeRecord(raw)
	if err == nil {
		t.Fatalf("expected failure on partial record")
	}
}

func TestEncodeDecodeTTLRecord(t *testing.T) {
	payload := []byte("\x01\x02\x03\x04\x05\x06\x07\x08hello-ttl")
	batch := Batch{
		SeqStart: 42,
		Records: []LogicalRecord{
			{Key: []byte("ttl_k"), Value: payload, Type: LogicalTypeTTL},
			{Key: []byte("put_k"), Value: []byte("put_v"), Type: LogicalTypePut},
		},
	}

	raw, err := EncodeRecord(batch)
	if err != nil {
		t.Fatalf("EncodeRecord failed: %v", err)
	}

	decoded, n, err := DecodeRecord(raw)
	if err != nil {
		t.Fatalf("DecodeRecord failed: %v", err)
	}
	if n != len(raw) {
		t.Fatalf("length mismatch: got %d, want %d", n, len(raw))
	}
	if len(decoded.Records) != 2 {
		t.Fatalf("expected 2 records, got %d", len(decoded.Records))
	}
	if decoded.Records[0].Type != LogicalTypeTTL || !bytes.Equal(decoded.Records[0].Value, payload) {
		t.Fatalf("TTL record value lost/corrupted: type=%d val=%q", decoded.Records[0].Type, decoded.Records[0].Value)
	}
	if decoded.Records[1].Type != LogicalTypePut || string(decoded.Records[1].Value) != "put_v" {
		t.Fatalf("second record corrupted: type=%d val=%q", decoded.Records[1].Type, decoded.Records[1].Value)
	}
}
