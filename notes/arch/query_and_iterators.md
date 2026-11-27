# Query Pipeline, Iterators, Caching & SDK Runtime Internals

This document covers the internal plumbing connecting raw storage blocks to user scans, caches, and the Python SDK so no subsystem remains a black box.

---

## 1. Multi-Way Iterator Stack (`iterators/`, `engine/`)

Because data for a single key can exist simultaneously in the active Memtable, frozen Memtables, and multiple SSTable levels, reads compose a layered iterator pipeline:

```mermaid
flowchart TD
    User["User / Server Caller"]
    Scan["scanIterator (start / end / prefix bounds + Seek)"]
    UserIt["Engine DB Iterator (skips tombstones & expired TTL)"]
    Ver["VersionFilterIterator (snapshot ReadSeq filter)"]
    Merge["MergeIterator (min-heap across sources)"]
    MT["MemtableIterator (SkipList)"]
    IM["Immutable Memtable Iterators"]
    SST["SSTable TableIterators (cached blocks)"]

    User --> Scan --> UserIt --> Ver --> Merge
    Merge --> MT
    Merge --> IM
    Merge --> SST
```

- **Heap Merging:** `MergeIterator` maintains a min-heap ordered by `InternalKey` (`userKey` ascending, `SeqNum` descending), yielding keys across all sources in globally sorted version order.
- **MVCC & Tombstone Resolution:** The engine iterator deduplicates older versions of the same user key, hides deletion tombstones, and filters expired TTL records on the fly.
- **Index-Backed Seek:** When scanning a range `[start, end)` or prefix, `scanIterator` calls `Seek(start)` or `Seek(prefix)` down through the `MergeIterator` to SSTable index blocks—avoiding full-database scans.

---

## 2. Composable Query Streams (`query/`, `iter/`)

For Go callers wanting functional transformations over scans, `query/` wraps cursor iterators in a lazy generic stream pipeline (`iter/core`, `iter/ops`, `iter/stream`):

- `Bridge` adapts `CursorIterator` into `core.Iterator[KV]`.
- `KVStream` chains lazy operators (`Filter`, `Map`, `Take`, `Skip`, `TakeWhile`, `DropWhile`) and terminal consumers (`Collect`, `Count`, `Reduce`, `ForEach`, `Any`, `All`, `None`) without materializing intermediate slices.

---

## 3. Block & Reader Caching (`internal/cache/`, `engine/`)

To avoid repeated file opens and block decompression on point and scan workloads:

- **`tableCache` (128-entry LRU):** Keeps open SSTable readers (along with their preloaded index blocks and Bloom filters) resident in memory, closing evicted file handles cleanly when unused.
- **Shared Block `LRUCache` (8 MB):** Stores decoded uncompressed `4 KB` data blocks keyed by table `FileNum` and byte offset so repeated reads in the same block hit RAM directly.

---

## 4. Python SDK Transport & Subprocess Lifecycle (`sdk/python/`)

The zero-dependency `vernkv` Python package bridges Python directly to Go speed without CGO:

1. **Binary Discovery:** Checks explicit path → `VERNKV_SERVER_BIN` env var → bundled `_bin/vernkv-server` inside installed wheels → `PATH` → automatic source build when inside the Go repo checkout.
2. **Managed Subprocess (`VernKV.local`):** Spawns `vernkv-server` bound to ephemeral `127.0.0.1:0` ports, waits for the single `VERNKV_READY` stdout handshake, spawns daemon pipe drainers (preventing stdout/stderr buffer stalls under load), and closes sockets + sends `SIGINT`/`SIGTERM` cleanly on `.close()`.
3. **Dual Transport Routing:**
   - **Fast Path (RESP2 TCP):** Uses thread-local persistent `TCP_NODELAY` sockets for `put`, `get`, `delete`, `vadd`, `vadd_batch`, `vsearch`, and `vdel`. Vectors serialize directly in C (`struct.pack`, or zero-copy `.tobytes()` for contiguous `float32` arrays) and `vadd_batch` pipelines up to 256 commands per flush.
   - **REST Path (HTTP Keep-Alive):** Handles health, stats, compaction, atomic multi-op KV batches (`POST /batch`), range/prefix scans (`GET /scan`), and HTTP-only remote URLs.
