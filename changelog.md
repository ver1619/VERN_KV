# 001 

### 2026-07-18

**Internal Formats** (**`internal`**)

- Defined the `InternalKey` structure, embedding user keys with sequence numbers.
- Added support for MVCC (Multi-Version Concurrency Control) via sequence tracking.
- Introduced `RecordTypeTTLValue` and `RecordTypeTombstone` for lifecycle management.

---

# 002 

### 2026-07-20

**Write-Ahead Log** (**`wal`**)

- Built a high-performance sequential log for extreme write durability.
- Added logical record decoding for `Put`, `Delete`, and `TTL` operations.
- Implemented safe log truncation and replay mechanisms for crash recovery.

**Memory Buffer** (**`memtable`**)

- Implemented a high-performance in-memory skiplist.
- Added lock-free traversal capabilities for fast read operations while buffering incoming writes.