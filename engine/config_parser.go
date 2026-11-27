// Parses INI-style kv_vault/.config files and human-readable byte sizes with strict path and bounds validation.
package engine

import (
	"bufio"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"github.com/ver1619/VERN_KV/sstable"
)

// ParseHumanSize parses strings like "4 MB", "64 KB", "1 GB", "4096" into bytes.
func ParseHumanSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty size string")
	}

	parts := strings.Fields(s)
	if len(parts) == 1 {
		// Pure number
		val, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid byte number: %s", parts[0])
		}
		if val < 0 {
			return 0, fmt.Errorf("size cannot be negative: %d", val)
		}
		return val, nil
	} else if len(parts) == 2 {
		val, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid numeric value: %s", parts[0])
		}
		if val < 0 {
			return 0, fmt.Errorf("size cannot be negative: %f", val)
		}

		unit := strings.ToUpper(parts[1])
		var mult float64
		switch unit {
		case "B", "BYTE", "BYTES":
			mult = 1
		case "KB", "K":
			mult = 1024
		case "MB", "M":
			mult = 1024 * 1024
		case "GB", "G":
			mult = 1024 * 1024 * 1024
		default:
			return 0, fmt.Errorf("unknown size unit: %s (expected B, KB, MB, GB)", parts[1])
		}
		return int64(val * mult), nil
	}
	return 0, fmt.Errorf("invalid size format: %s", s)
}

// DefaultConfigFileContent returns a fully commented default .config template.
func DefaultConfigFileContent() string {
	return `# VernKV Internal Configuration File (.config)
# Modify properties below. Changes take effect on database start/reload.

[WAL]
Sync Mode = per-write fsync
WAL Directory = wal

[MEMTABLE]
Size Limit = 4 MB

[STORAGE]
Block Size = 4 KB
Compression = None

[COMPACTION]
L0 Trigger = 4
L1 Max Bytes = 64 MB

[LIMITS]
Max Key Size = 64 KB
Max Value Size = 8 MB
`
}

// ParseConfigFile parses an INI-style .config content into a Config struct.
// Flags strict errors with line numbers if syntax or values are invalid.
func ParseConfigFile(content string) (*Config, error) {
	cfg := DefaultConfig()
	scanner := bufio.NewScanner(strings.NewReader(content))

	lineNum := 0
	currentSection := ""

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		// Section header e.g. [WAL]
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			currentSection = strings.ToUpper(strings.TrimSpace(line[1 : len(line)-1]))
			switch currentSection {
			case "WAL", "MEMTABLE", "STORAGE", "COMPACTION", "LIMITS":
				// Valid section
			default:
				return nil, fmt.Errorf("Line %d: Unknown section header [%s]. Allowed: [WAL], [MEMTABLE], [STORAGE], [COMPACTION], [LIMITS]", lineNum, currentSection)
			}
			continue
		}

		// Key-Value pair
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("Line %d: Syntax error: expected 'Key = Value' pair, got '%s'", lineNum, line)
		}

		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])

		if key == "" {
			return nil, fmt.Errorf("Line %d: Empty property key", lineNum)
		}
		if val == "" {
			return nil, fmt.Errorf("Line %d: Property '%s' cannot have an empty value", lineNum, key)
		}

		keyNormalized := strings.ToLower(strings.ReplaceAll(key, " ", ""))

		switch currentSection {
		case "WAL":
			switch keyNormalized {
			case "syncmode", "syncwrites", "sync":
				valLower := strings.ToLower(val)
				if valLower == "per-write fsync" || valLower == "per-write" || valLower == "enabled" || valLower == "true" || valLower == "1" || valLower == "sync" {
					cfg.SyncWrites = true
				} else if valLower == "buffered" || valLower == "disabled" || valLower == "false" || valLower == "0" || valLower == "async" {
					cfg.SyncWrites = false
				} else {
					return nil, fmt.Errorf("Line %d: Invalid Sync Mode '%s'. Allowed: 'per-write fsync', 'buffered', 'enabled', 'disabled'", lineNum, val)
				}
			case "waldirectory", "waldir":
				cleaned := filepath.Clean(val)
				if cleaned == "." || !filepath.IsLocal(cleaned) || strings.ContainsAny(cleaned, `/\`) {
					return nil, fmt.Errorf("Line %d: WAL Directory '%s' must be a single local subdirectory name", lineNum, val)
				}
				cfg.WalDir = cleaned
			default:
				return nil, fmt.Errorf("Line %d: Unknown key '%s' in section [WAL]. Allowed: 'Sync Mode', 'WAL Directory'", lineNum, key)
			}

		case "MEMTABLE":
			switch keyNormalized {
			case "sizelimit", "memtablesizelimit":
				bytes, err := ParseHumanSize(val)
				if err != nil {
					return nil, fmt.Errorf("Line %d: Invalid Memtable Size Limit '%s': %v", lineNum, val, err)
				}
				if bytes < 64*1024 {
					return nil, fmt.Errorf("Line %d: Memtable Size Limit must be at least 64 KB", lineNum)
				}
				cfg.MemtableSizeLimit = int(bytes)
			default:
				return nil, fmt.Errorf("Line %d: Unknown key '%s' in section [MEMTABLE]. Allowed: 'Size Limit'", lineNum, key)
			}

		case "STORAGE":
			switch keyNormalized {
			case "blocksize":
				bytes, err := ParseHumanSize(val)
				if err != nil {
					return nil, fmt.Errorf("Line %d: Invalid Block Size '%s': %v", lineNum, val, err)
				}
				if bytes < 512 {
					return nil, fmt.Errorf("Line %d: Block Size must be at least 512 Bytes", lineNum)
				}
				cfg.BlockSize = int(bytes)

			case "compression", "compressiontype":
				valUpper := strings.ToUpper(val)
				switch valUpper {
				case "NONE", "0":
					cfg.CompressionType = sstable.NoCompression
				case "ZLIB", "1":
					cfg.CompressionType = sstable.ZlibCompression
				case "SNAPPY", "2":
					cfg.CompressionType = sstable.SnappyCompression
				case "ZSTD", "3":
					cfg.CompressionType = sstable.ZstdCompression
				default:
					return nil, fmt.Errorf("Line %d: Unknown Compression '%s'. Allowed: 'None', 'Zlib', 'Snappy', 'Zstd'", lineNum, val)
				}

			default:
				return nil, fmt.Errorf("Line %d: Unknown key '%s' in section [STORAGE]. Allowed: 'Block Size', 'Compression'", lineNum, key)
			}

		case "COMPACTION":
			switch keyNormalized {
			case "l0trigger", "l0compactiontrigger":
				n, err := strconv.Atoi(val)
				if err != nil || n <= 0 {
					return nil, fmt.Errorf("Line %d: L0 Trigger must be a positive integer, got '%s'", lineNum, val)
				}
				cfg.L0CompactionTrigger = n

			case "l1maxbytes":
				bytes, err := ParseHumanSize(val)
				if err != nil {
					return nil, fmt.Errorf("Line %d: Invalid L1 Max Bytes '%s': %v", lineNum, val, err)
				}
				if bytes < 1024*1024 {
					return nil, fmt.Errorf("Line %d: L1 Max Bytes must be at least 1 MB", lineNum)
				}
				cfg.L1MaxBytes = bytes

			default:
				return nil, fmt.Errorf("Line %d: Unknown key '%s' in section [COMPACTION]. Allowed: 'L0 Trigger', 'L1 Max Bytes'", lineNum, key)
			}

		case "LIMITS":
			switch keyNormalized {
			case "maxkeysize":
				bytes, err := ParseHumanSize(val)
				if err != nil {
					return nil, fmt.Errorf("Line %d: Invalid Max Key Size '%s': %v", lineNum, val, err)
				}
				if bytes <= 0 {
					return nil, fmt.Errorf("Line %d: Max Key Size must be positive", lineNum)
				}
				cfg.MaxKeySize = int(bytes)

			case "maxvaluesize":
				bytes, err := ParseHumanSize(val)
				if err != nil {
					return nil, fmt.Errorf("Line %d: Invalid Max Value Size '%s': %v", lineNum, val, err)
				}
				if bytes <= 0 {
					return nil, fmt.Errorf("Line %d: Max Value Size must be positive", lineNum)
				}
				cfg.MaxValueSize = int(bytes)

			default:
				return nil, fmt.Errorf("Line %d: Unknown key '%s' in section [LIMITS]. Allowed: 'Max Key Size', 'Max Value Size'", lineNum, key)
			}

		default:
			return nil, fmt.Errorf("Line %d: Key-value pair '%s' found outside of any section. Specify a section header e.g. [WAL]", lineNum, line)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed reading config: %v", err)
	}

	return cfg, nil
}
