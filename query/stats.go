// Operational statistics struct returned by DB.Stats() summarizing operations, WAL, memtable, SSTable levels, cache, and compaction metrics.
package query

// DBStats holds operational statistics for the database.
type DBStats struct {
	// Operations
	PutCount     uint64
	GetCount     uint64
	DeleteCount  uint64
	ScanCount    uint64
	BatchCount   uint64
	BatchOpCount uint64

	// Compaction & Recovery
	FlushCount        uint64
	CompactCount      uint64
	ActiveCompactions int
	RecoveredFromWAL  bool

	// Cache
	CacheHits    uint64
	CacheMisses  uint64
	CacheSize    int // capacity in bytes
	CacheUsage   int // current usage in bytes

	// Bloom filter
	BloomHits   uint64
	BloomMisses uint64

	// Storage
	ActiveLevel0  int
	TotalSSTables int
	MemtableSize  int
	TotalDiskSize int64

	// Per-level SST info
	LevelFiles [7]int
	LevelBytes [7]int64

	// Memtable detail
	MemtableEntries int
	FlushThreshold  int // MemtableSizeLimit from config

	// WAL
	WALSegmentCount int
	WALTotalSize    int64
	ActiveWALName   string
	SyncWrites      bool

	// Engine config
	CompressionType int
	BlockSize       int

	// Debug internals
	NextSeq     uint64
	NextFileNum uint64
}
