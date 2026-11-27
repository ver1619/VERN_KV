package sstable

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"
	"github.com/ver1619/VERN_KV/internal"
)

func TestCompression(t *testing.T) {
	data := []byte("hello world hello world hello world hello world")
	compressed := compress(data)
	// Verify compression and decompression.
	t.Logf("Compression: %d -> %d", len(data), len(compressed))

	decompressed, err := decompress(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, decompressed) {
		t.Fatalf("Decompressed data mismatch")
	}
}

func TestEndToEndCompression(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ctype int
	}{
		{"none", NoCompression},
		{"zlib", ZlibCompression},
		{"snappy", SnappyCompression},
		{"zstd_flate", ZstdCompression},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.sst")
			b, err := NewBuilderWithOptions(path, BuilderOptions{
				BlockSize:       512,
				CompressionType: tc.ctype,
			})
			if err != nil {
				t.Fatal(err)
			}
			val := bytes.Repeat([]byte("compressible-payload-"), 10)
			for i := 0; i < 50; i++ {
				k := internal.EncodeInternalKey([]byte(fmt.Sprintf("k-%03d", i)), 1, internal.RecordTypeValue)
				if err := b.Add(k, val); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}

			it, err := NewIterator(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer it.Close()

			count := 0
			for it.SeekToFirst(); it.Valid(); it.Next() {
				if !bytes.Equal(it.Value(), val) {
					t.Fatalf("value mismatch at entry %d", count)
				}
				count++
			}
			if it.Err() != nil {
				t.Fatalf("iterator error: %v", it.Err())
			}
			if count != 50 {
				t.Fatalf("expected 50 entries, got %d", count)
			}
		})
	}
}
