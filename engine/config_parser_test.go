package engine

import (
	"testing"
	"github.com/ver1619/VERN_KV/sstable"
)

func TestParseHumanSize(t *testing.T) {
	tests := []struct {
		input    string
		expected int64
		hasErr   bool
	}{
		{"4096", 4096, false},
		{"4 KB", 4096, false},
		{"16 MB", 16 * 1024 * 1024, false},
		{"1 GB", 1024 * 1024 * 1024, false},
		{"512 B", 512, false},
		{"0", 0, false},
		{"invalid", 0, true},
		{"10 XYZ", 0, true},
		{"-5 MB", 0, true},
	}

	for _, tt := range tests {
		got, err := ParseHumanSize(tt.input)
		if (err != nil) != tt.hasErr {
			t.Errorf("ParseHumanSize(%q) error = %v, expected err = %v", tt.input, err, tt.hasErr)
		}
		if !tt.hasErr && got != tt.expected {
			t.Errorf("ParseHumanSize(%q) = %d, want %d", tt.input, got, tt.expected)
		}
	}
}

func TestParseConfigFile_Valid(t *testing.T) {
	content := `
# Custom config
[WAL]
Sync Mode = buffered
WAL Directory = custom_wal

[MEMTABLE]
Size Limit = 16 MB

[STORAGE]
Block Size = 8 KB
Compression = Snappy

[COMPACTION]
L0 Trigger = 6
L1 Max Bytes = 128 MB

[LIMITS]
Max Key Size = 128 KB
Max Value Size = 16 MB
`
	cfg, err := ParseConfigFile(content)
	if err != nil {
		t.Fatalf("unexpected error parsing valid config: %v", err)
	}

	if cfg.SyncWrites != false {
		t.Errorf("expected SyncWrites = false, got true")
	}
	if cfg.WalDir != "custom_wal" {
		t.Errorf("expected WalDir = custom_wal, got %s", cfg.WalDir)
	}
	if cfg.MemtableSizeLimit != 16*1024*1024 {
		t.Errorf("expected MemtableSizeLimit = 16MB, got %d", cfg.MemtableSizeLimit)
	}
	if cfg.BlockSize != 8*1024 {
		t.Errorf("expected BlockSize = 8KB, got %d", cfg.BlockSize)
	}
	if cfg.CompressionType != sstable.SnappyCompression {
		t.Errorf("expected CompressionType = Snappy, got %d", cfg.CompressionType)
	}
	if cfg.L0CompactionTrigger != 6 {
		t.Errorf("expected L0CompactionTrigger = 6, got %d", cfg.L0CompactionTrigger)
	}
	if cfg.L1MaxBytes != 128*1024*1024 {
		t.Errorf("expected L1MaxBytes = 128MB, got %d", cfg.L1MaxBytes)
	}
	if cfg.MaxKeySize != 128*1024 {
		t.Errorf("expected MaxKeySize = 128KB, got %d", cfg.MaxKeySize)
	}
	if cfg.MaxValueSize != 16*1024*1024 {
		t.Errorf("expected MaxValueSize = 16MB, got %d", cfg.MaxValueSize)
	}
}

func TestParseConfigFile_InvalidSyntaxAndValues(t *testing.T) {
	invalidConfigs := []struct {
		name    string
		content string
	}{
		{
			"Unknown Section",
			"[UNKNOWN_SECTION]\nfoo = bar",
		},
		{
			"Unknown Key in WAL",
			"[WAL]\nUnknownKey = val",
		},
		{
			"Invalid Sync Mode Value",
			"[WAL]\nSync Mode = SuperFast",
		},
		{
			"Key Outside Section",
			"Sync Mode = per-write fsync",
		},
		{
			"Invalid Memtable Size",
			"[MEMTABLE]\nSize Limit = invalid_size",
		},
		{
			"Too Small Memtable Size",
			"[MEMTABLE]\nSize Limit = 10 KB",
		},
		{
			"Invalid Compression",
			"[STORAGE]\nCompression = SuperCompress",
		},
		{
			"WAL Path Traversal Parent",
			"[WAL]\nWAL Directory = ../../evil",
		},
		{
			"WAL Path Traversal Absolute",
			"[WAL]\nWAL Directory = /tmp/evil",
		},
	}

	for _, tt := range invalidConfigs {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseConfigFile(tt.content)
			if err == nil {
				t.Errorf("expected error for invalid config %s, but got nil", tt.name)
			}
		})
	}
}
