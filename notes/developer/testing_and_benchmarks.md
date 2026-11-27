# Testing Strategy & Reproducible Benchmarks

How correctness, crash durability, cross-process locking, and performance are verified across VernKV.

---

## 1. Automated Test Coverage

| Suite | Command | What It Verifies |
|---|---|---|
| **Static Lint** | `go vet ./...` | Suspicious constructs, format mismatches, and unsafe patterns |
| **Core Storage** | `go test -count=1 ./engine/... ./wal/... ./memtable/... ./sstable/... ./manifest/...` | CRUD, snapshots, TTL expiration, compaction deduplication & tombstone GC, config bounds, AES-GCM/PBKDF2 credentials, chaos/fault injection |
| **Process Locking** | `go test -v -run TestOpenLockContention ./engine/...` | Spawns child OS processes verifying `<dir>/LOCK` blocks concurrent opens with `ErrDBLocked` and releases cleanly |
| **Crash & Determinism** | `go test -count=1 ./tests/...` | Abrupt WAL recovery, segment truncation, replay repeatability, and persistence |
| **Vectors & Server** | `go test -count=1 ./vector/... ./server/...` | `FlatIndex` & `HNSWIndex` recall/filters/TTL/recovery; HTTP Basic Auth, `value_b64`, `413` limits, RESP2 auth, CRLF sanitization, `VADD`/`VSEARCH`/`VDEL`/`VINFO` |
| **CLI REPL** | `go test -count=1 ./cmd/vernkv-cli/...` | `OPEN`, `PUT`, `PUTEX`, `BATCH`/`END`, `DUMP`/`RESTORE`, and `.config` editing |
| **Python SDK** | `make test-py` | Builds a real `.whl`, installs into a clean venv, and runs `python -W error` against live `vernkv-server` (RESP2 fast path, HTTP fallback, RAG, cache, memory, persistence) |

Run the full verification matrix in one command:

```bash
make test
```

---

## 2. Benchmark Hardware & Reproducibility Notice

> **Hardware Accountability Note:**  
> All recorded numbers below were measured on **`Intel(R) Core(TM) i7-8650U CPU @ 1.90GHz (2.11 GHz), 16.0 GB RAM`** (`linux/amd64`).  
> Faster CPUs, higher core counts, and modern NVMe SSDs will achieve higher throughput and lower `fsync` latency. Use the commands in Section 4 to reproduce these measurements on your own machine.

---

## 3. Recorded Benchmarks

### Engine & Storage

| Benchmark | Measured Result | Notes |
|---|---|---|
| `BenchmarkPut` | `9.83 µs/op` (`9827 ns/op`) | Buffered WAL + Memtable write |
| `BenchmarkGet` | `4.28 µs/op` (`4283 ns/op`) | Active/memtable point lookup |
| `BenchmarkPutSync` | `6.40 ms/op` (`6402337 ns/op`) | Single-writer per-write `fsync` |
| `BenchmarkGroupCommitParallelSync` | `1.64 ms/op` (`1644808 ns/op`) | Concurrent writers batched into one `fsync` |
| `BenchmarkBatchPut100` | `380.9 µs/op` (`380930 ns/op`) | Atomic 100-entry `WriteBatch` |
| `BenchmarkMemtableInsert` | `2.84 µs/op` (`2839 ns/op`) | Lock-free-read skip list insert |
| `BenchmarkMemtableGet` | `1.15 µs/op` (`1148 ns/op`) | Skip list lookup |
| `BenchmarkSSTableSeek` | `12.44 µs/op` (`12439 ns/op`) | Index seek + cached/compressed block decode |
| `BenchmarkRESPSetGet` | `93.36 µs/op` (`847 B/op`) | TCP RESP2 round-trip (`SyncWrites: false`) |

### Pure-Go Vector Search (`384 dims × 10,000 vectors`)

| Index Type | Measured Query Latency | Allocations |
|---|---|---|
| `BenchmarkFlatSearch384d10k-8` | **`6.00 ms/op`** (`5995730 ns/op`) | `2288 B/op` (`7 allocs/op`) |
| `BenchmarkHNSWSearch384d10k-8` | **`2.43 ms/op`** (`2427998 ns/op`) | `121382 B/op` (`891 allocs/op`) |

### Python SDK Transport (`1,000 × 384d` vectors, `FlatIndex`, `sync_writes=False`)

| Transport | 1k Vector Ingest (`vadd_batch`) | 100 Search Queries (`vsearch`, `top_k=5`) |
|---|---|---|
| **RESP2 Binary Pipeline (`struct.pack`)** | **`74.4 ms`** | **`42.0 ms`** (**`0.42 ms/query`**) |
| HTTP JSON Fallback | `346.7 ms` | `103.0 ms` (`1.03 ms/query`) |

---

## 4. Reproduce Benchmarks on Your System

```bash
# Storage, server, and vector benchmarks
go test -run=^$ -bench=. -benchmem ./memtable/... ./wal/... ./sstable/... ./manifest/... ./server/... ./vector/...
go test -run=^$ -bench=. -benchmem -benchtime=1s ./engine/...
```

For the Python RESP2-vs-HTTP vector throughput test, follow Test 6 in [notes/dev-test/vern_ai.md](../dev-test/vern_ai.md).
