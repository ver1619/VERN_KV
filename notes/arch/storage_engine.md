# Storage Engine Architecture (`engine/`)

VernKV's core storage engine (`engine/`) is a **Log-Structured Merge-Tree (LSM-Tree)** modeled after LevelDB/RocksDB. Instead of updating B-tree pages randomly in place on disk, VernKV turns random writes into sequential log appends and sorted immutable table merges.

---

## High-Level Data Flow

```mermaid
flowchart TD
    Write["Write Request (Put / PutWithTTL / Delete / WriteBatch)"]
    GC["Group Commit Queue (maxGroupCommitOps = 64)"]
    WAL["WAL Segment Append & Optional Fsync (wal/)"]
    Mem["Active Memtable SkipList (4 MB limit)"]
    Imm["Frozen Immutable Memtable"]
    Flush["Background Flush Worker"]
    L0["Level 0 SSTables (overlapping key ranges)"]
    Compact["Background Compaction Worker (L0..L6)"]
    LN["Levels L1..L6 SSTables (non-overlapping key ranges)"]
    Manifest["Atomic MANIFEST Journal (manifest/)"]

    Write --> GC
    GC --> WAL
    WAL --> Mem
    Mem -->|"size >= MemtableSizeLimit"| Imm
    Imm --> Flush
    Flush --> L0
    Flush --> Manifest
    L0 -->|"files >= L0CompactionTrigger (4)"| Compact
    Compact --> LN
    Compact --> Manifest
```

---

## 1. Write Path & Group Commit

1. **Input & Size Validation:** `DB.Put`, `DB.PutWithTTL`, `DB.Delete`, and `DB.CommitBatch` enforce `MaxKeySize` (default `64 KB`) and `MaxValueSize` (default `8 MB`), returning `ErrPayloadTooLarge` if exceeded.
2. **TTL Envelope:** `PutWithTTL` prepends an 8-byte little-endian nanosecond expiration timestamp (`time.Now().Add(ttl).UnixNano()`) and marks the record as `wal.LogicalTypeTTL` (`internal.RecordTypeTTLValue`).
3. **Group Commit (`engine/group_commit.go`):** Concurrent writers push tasks onto a mutex-guarded queue (`writeQueue`) capped at `maxGroupCommitOps = 64` per batch. One active leader drains pending tasks, assigns monotonic sequence numbers (`nextSeq`), appends one combined WAL batch (with one `fsync` when `SyncWrites` is enabled), inserts into the active `Memtable`, and wakes all waiting writers.
4. **Memtable Rotation (`engine/flush.go`):** Once the active `Memtable` reaches `MemtableSizeLimit` (default `4 MB`), it is promoted into the `immutables` slice, a fresh `Memtable` is installed atomically, and an asynchronous flush writes an `L0` SSTable (`%06d.sst`), records it in `MANIFEST`, and truncates obsolete WAL segments (`wal.Truncate`).

---

## 2. Read Path & Caching (`Get` & `Scan`)

```mermaid
flowchart LR
    Get["Get(key)"] --> Lock["RLock DB + Snapshot Seq Watermark"]
    Lock --> Active["1. Active Memtable"]
    Active -->|Miss| Imms["2. Immutable Memtables (newest -> oldest)"]
    Imms -->|Miss| L0["3. L0 SSTables (newest -> oldest FileNum)"]
    L0 -->|Miss| L16["4. L1..L6 SSTables (binary-search KeyRange)"]
    L16 -->|Bloom Filter Check| Skip["Skip File if MayContain == false"]
    L16 -->|Bloom Hit / Uncertain| Cache["8 MB LRU Block Cache & 128-Handle TableCache"]
    Cache --> Check["Check Tombstone & TTL Expiry"]
```

- **Level Ordering:** Within `L0`, files can contain overlapping keys, so VernKV searches `L0` from **highest `FileNum` to lowest**. Across `L1`–`L6` (`NumLevels = 7`), ranges are disjoint and sorted cleanly.
- **Caching:**
  - `tableCache` (`engine/table_cache.go`) caches up to `defaultTableCacheCapacity = 128` open `*sstable.Reader` instances in an LRU so point lookups do not re-open files and re-parse SSTable footers/indexes on every call.
  - Shared `cache.LRUCache` (`8 MB`) caches uncompressed SSTable data blocks keyed by `(FileNum, BlockOffset)`.
- **Range & Prefix Scans (`engine/scan_iterator.go`):** Multi-way `MergeIterator` combines the active memtable, immutable memtables, and relevant SSTables. `scanIterator` uses index-backed `Seek(start/prefix)` rather than scanning from the first key in the database, stopping early once keys pass the `end` bound or prefix.

---

## 3. Snapshots, MVCC Deduplication & Compaction

- **Point-in-Time Snapshots (`engine/snapshot.go`):** `DB.GetSnapshot()` captures `ReadSeq = nextSeq - 1` into a doubly linked list. Readers with a snapshot pass `VersionFilterIterator` so newer sequence numbers are invisible.
- **Compaction (`engine/compaction.go`):**
  - Triggered when `L0` reaches `L0CompactionTrigger` (default `4`) or `L1` exceeds `L1MaxBytes` (default `64 MB`, scaling 10× per deeper level).
  - Deduplicates older MVCC versions **below** the oldest active snapshot watermark (`getOldestSnapshotSeq()`).
  - Drops deletion tombstones once no deeper level contains overlapping key ranges, and purges TTL-expired records.
  - Guards against creating empty `.sst` files when every record in a compaction is dropped.

---

## 4. Database Locking, Config & Vault Security (`kv_vault/`)

- **Cross-Process `LOCK` (`engine/lock_unix.go`, `engine/lock_windows.go`):** `Open()` acquires an exclusive OS advisory lock (`fcntl F_SETLK` on Unix/Linux, `LockFileEx` on Windows) on `<dir>/LOCK` and releases it on `Close()`. Prevents two OS processes (such as `vernkv-cli` and `vernkv-server`) from opening and corrupting the same database simultaneously.
- **Configuration (`<dir>/kv_vault/.config`):** INI-style config parsed strictly by `engine/config_parser.go` (validating section headers, human sizes, compression codec, and restricting `WAL Directory` to a single local subdirectory via `filepath.IsLocal`). Programmatic `*Config` overrides `.config`, which overrides `DefaultConfig()`.
- **Encrypted Credentials (`<dir>/kv_vault/.credentials`):** Passwords are hashed with **PBKDF2-HMAC-SHA256** (`100,000` iterations, 16-byte random salt) and serialized JSON credentials are encrypted with **AES-256-GCM** using either `VERNKV_MASTER_KEY` or a per-vault cryptographically random 32-byte `.vault.key` (`0600`).
