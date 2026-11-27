# Core Storage Architecture (`WAL`, `Memtable`, `SSTable`, `Manifest`)

VernKV organizes storage into four cooperating layers so writes stay sequential and fast, while reads use sorted indexes and filters to minimize disk I/O.

---

## End-to-End Storage Stack

```mermaid
flowchart TB
    K["InternalKey (UserKey + 56-bit SeqNum + 8-bit Type)"]
    WAL["Write-Ahead Log (wal/) - Append-Only Crash Ledger"]
    MEM["Memtable (memtable/) - Sorted In-Memory Skip List"]
    SST["SSTables (sstable/) - Immutable Compressed L0..L6 Files"]
    MAN["MANIFEST (manifest/) - Atomic Level Metadata Journal"]

    K --> WAL
    K --> MEM
    MEM -->|"Flush at 4 MB"| SST
    SST --> MAN
```

---

## 1. Internal Key Format & Ordering (`internal/`)

Every entry stored in Memtables and SSTables wraps the caller's key in an canonical **InternalKey**:

```text
+-----------------------+-----------------------------------+
| User Key (N bytes)    | Packed Trailer (8 bytes, LE)      |
|                       | [SeqNum (56 bits) | Type (8 bits)]|
+-----------------------+-----------------------------------+
```

- **Record Types:**
  - **Deletion Tombstone (`0x00`)** — Marks a deleted key until compaction safely drops older versions.
  - **Standard Value (`0x01`)** — Standard put value bytes.
  - **TTL Value (`0x02`)** — Value prefixed with an 8-byte nanosecond expiration timestamp.

- **Sort Order (`Comparator`):**
  - Keys sort **ascending** by User Key bytes, then **descending** by `SeqNum`.
  - Seeking for a user key therefore always lands directly on its **newest** version first.

---

## 2. Write-Ahead Log (`wal/`)

The WAL guarantees that committed writes survive process crashes before they are flushed into permanent tables.

- **Segmented Files:** Append-only segments (`wal_000001.log`, etc.) roll over automatically at `64 MB`.
- **Checksummed Framing:** Each WAL batch record includes a `CRC32` checksum, total length, record type, starting sequence number, entry count, and encoded logical operations (`Put`, `Delete`, `TTL`).
- **Crash Replay & Truncation:**
  - On startup, the engine replays `MANIFEST` first to establish `NextSeq`, then scans WAL segments in order and inserts any records newer than the persisted sequence watermark into the active Memtable.
  - After a Memtable flushes cleanly to an `L0` SSTable and updates `MANIFEST`, older segments below that watermark are safely removed.

---

## 3. Memtable & Lock-Free-Read Skip List (`memtable/`)

The Memtable buffers incoming mutations in RAM and serves hot reads at microsecond latency.

- **Probabilistic Skip List:** Ordered strictly by the internal comparator. Forward pointers use atomic loads so concurrent readers traverse without holding write locks.
- **Byte Accounting & Rotation:** Tracks cumulative entry byte usage in RAM. Once size reaches `MemtableSizeLimit` (default `4 MB`), the active Memtable freezes as an immutable snapshot and a background worker flushes it to Level `0`.

---

## 4. Sorted String Tables (`sstable/`)

SSTables are immutable sorted files on disk designed for fast point lookups (`O(1)` filter skip + single data block read) and ordered range scans.

```mermaid
flowchart LR
    DB["Data Blocks (4 KB target, prefix-compressed + codec)"]
    BF["Bloom Filter Meta Block"]
    MI["Meta-Index Block"]
    IB["Index Block (shortest separator keys -> BlockHandle)"]
    FT["48-Byte Fixed Footer (handles + magic number)"]

    DB --> BF --> MI --> IB --> FT
```

- **Data Blocks & Prefix Compression:** Keys share common byte prefixes with periodic restart points, allowing binary search inside each `4 KB` block without scanning linearly.
- **Compression Codecs:** Supports **None (`0`)**, **Zlib (`1`)**, pure-Go **Snappy (`2`)**, and pure-Go flate-backed **Zstd (`3`)**. If compressed output does not beat raw size by more than 2 bytes, the block stores uncompressed bytes automatically.
- **Index Separators:** Boundary keys between consecutive data blocks are shortened cleanly while preserving strict sort order, shrinking index memory.
- **Bloom Filters:** Built from all user keys in the table using CRC32-derived hashes so absent point lookups skip irrelevant SSTable data blocks completely.

---

## 5. Atomic `MANIFEST` Journal (`manifest/`)

`MANIFEST` is the durable registry tracking which SSTables belong to each level (`L0`–`L6`), along with `NextFileNum` and `LastSeq` watermarks.

- **Incremental Edits:** Every flush or compaction appends a length-prefixed, CRC-checked edit record (`AddTable`, `DeleteTable`, `NextFileNum`, `LastSeq`).
- **Crash-Safe Rewrites:** Compaction of the manifest itself writes a fresh snapshot to a temporary file, calls `fsync`, atomically renames it over `MANIFEST`, and syncs the parent directory so crashes never leave a corrupt journal.
