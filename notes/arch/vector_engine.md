# Vector Search Engine Architecture (`vector/`)

VernKV embeds a **100% pure-Go vector index** directly on top of its LSM storage engine—requiring zero CGO toolchains, C++ libraries, or external sidecar databases.

---

## 1. Storage Layout & Atomic Persistence

Vectors, metadata, and document chunks are persisted inside the same `engine.DB` instance under reserved prefixes using a single atomic `WriteBatch`:

```mermaid
sequenceDiagram
    participant Caller as Client (HTTP / RESP2 / Go)
    participant Store as vector.Store
    participant Index as In-Memory Index (Flat / HNSW)
    participant LSM as engine.DB (WAL + SSTables)

    Caller->>Store: Upsert(index, opts, items)
    Store->>Store: Validate index name, dim, float32 values, TTL
    Store->>LSM: CommitBatch(_vcfg:, _vec:, _vmeta:, _vdoc:)
    LSM-->>Store: Durable Commit Confirmed
    Store->>Index: Insert / Update normalized float32 slots + meta + expiry
    Store-->>Caller: Success
```

### Reserved Key Prefixes
- `_vcfg:<index>` — JSON index configuration (`Name`, `Metric`, `Type`, `Dim`)
- `_vec:<index>:<id>` — 16-byte header (`[1B version=1][1B metric][1B indexType][1B reserved][4B dim][8B expiresAtNano]`) followed by packed IEEE-754 little-endian `float32` coordinates
- `_vmeta:<index>:<id>` — JSON metadata dictionary (optional)
- `_vdoc:<index>:<id>` — Raw UTF-8 document text chunk (optional)

Index names disallow colons, slashes, whitespace, and ASCII control characters so key splitting (`<index>:<id>`) stays unambiguous even when document IDs contain colons or paths.

---

## 2. In-Memory Index Algorithms

Both index implementations satisfy a unified `VectorIndex` interface and support concurrent readers (`sync.RWMutex`):

### A. `FlatIndex` (Exact Search)
- Stores all live vectors in a single contiguous `[]float32` slab (`count * dim` elements) with `idToSlot` tracking.
- Evaluates similarity across live slots using **8-wide unrolled `DotProduct` and `L2Squared` loops**, maintaining a bounded `topK` min-heap.
- Performs `O(1)` deletes by swapping the last slot into the deleted position.
- Best for datasets up to ~50K–100K vectors where **100% exact recall** and zero graph tuning are desired.

### B. `HNSWIndex` (Approximate Graph Search)
- Hierarchical Navigable Small World graph (`M = 16`, `efConstruction = 200`, `efSearch = 64`).
- Greedy top-down descent locates an entry neighborhood on upper layers before beam searching layer `0`.
- Upserts safely allocate a new node and mark the previous node deleted, triggering automatic graph compaction whenever tombstones exceed 50% (past 1,024 nodes).
- **Hybrid Exact Filtered Fallback:** When a metadata `Filter` is supplied, beam search oversamples (`max(efSearch, topK * 8)`). If selective metadata predicates yield fewer than `topK` hits from the graph walk, the index automatically falls back to scanning remaining live matching nodes so selective queries never miss valid matches.

---

## 3. Similarity Metrics, Filters & TTL Consistency

- **Metrics:**
  - `cosine` *(default)* — Vectors are unit-normalized on insert/query (`score = dot(a, b)` in `[-1, 1]`, higher = more similar)
  - `dot` / `ip` — Raw inner product (`higher = more similar`)
  - `l2` / `euclidean` — Negative squared Euclidean distance (`score = -||a - b||^2`, higher / closer to `0` = closer)
- **Metadata Filters (`MatchFilter`):** Evaluated completely in memory (`meta` cache) without hitting SSTables per candidate; supports exact field equality and `$eq`, `$ne`, `$in`, `$gt`, `$gte`, `$lt`, `$lte`.
- **Two-Layer TTL:** When `ttl_seconds > 0`, every backing KV key uses `PutWithTTL`, and the in-memory vector slot tracks `expiresAtNano`. Search immediately skips expired entries in memory even before LSM compaction physically reclaims the disk records.
- **Lazy Document Fetching & Boot Recovery:** Search touches `db.Get(_vdoc:...)` **only** for the final `topK` winners (when `IncludeDoc` is enabled). On server startup, `OpenStore` scans `_vcfg:`, `_vmeta:`, and `_vec:` via `NewPrefixIterator` to rebuild all indexes automatically.
