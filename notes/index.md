# VernKV Documentation Hub

Welcome to the documentation hub for **VernKV (`github.com/ver1619/VERN_KV`)** (`v1.0.0.post1`) — an embeddable, pure-Go **LSM-Tree Key-Value & Vector Search Database** with a zero-dependency **Python AI SDK (`vernkv`)** targeting **Linux and Windows**.

> [!IMPORTANT]
> **Windows Users:** Shell commands in these guides use Linux/POSIX Bash syntax (`export`, `mkdir -p`, `cat <<'EOF'`, `source ...`). Please run them in **Git Bash** (included with [Git for Windows](https://gitforwindows.org/)), or see the native PowerShell commands noted in the setup guides.

---

## Documentation Map

```mermaid
flowchart LR
    Hub["notes/index.md (Documentation Hub)"]
    Arch["notes/arch/ (System Internals)"]
    Dev["notes/developer/ (Contributors & Benchmarks)"]
    Vern["notes/vern/ (End-User & Python SDK)"]
    Lab["notes/dev-test/ (Hands-On Walkthroughs)"]

    Hub --> Arch
    Hub --> Dev
    Hub --> Vern
    Hub --> Lab

    Arch --> A1["storage_engine.md"]
    Arch --> A2["architecture.md"]
    Arch --> A3["network_server.md"]
    Arch --> A4["vector_engine.md"]
    Arch --> A5["query_and_iterators.md"]

    Dev --> D1["workflow.md"]
    Dev --> D2["testing_and_benchmarks.md"]

    Vern --> U1["getting_started.md"]
    Vern --> U2["python_sdk.md"]
    Vern --> U3["vault_credentials_config.md"]
    Vern --> U4["cli_reference.md"]
    Vern --> U5["server_and_vectors.md"]

    Lab --> L1["vern.md"]
    Lab --> L2["vern_ai.md"]
```

---

## 1. System Architecture (`notes/arch/`)

Deep dives into how VernKV persists writes, merges tables, serves network protocols, indexes vectors, and runs query streams:

- **[Storage Engine Overview](arch/storage_engine.md)** — Write/read lifecycles, WAL group commit, LSM levels (`L0`–`L6`), MVCC compaction, snapshots, TTL expiration, table/block caching, `LOCK`, and `kv_vault` security.
- **[Core Storage Architecture](arch/architecture.md)** — Internal key comparator, CRC32 WAL segments & truncation, lock-free-read skip list Memtables, prefix-compressed SSTables with Bloom filters & codecs, and atomic `MANIFEST` rewrites.
- **[Network Server Architecture](arch/network_server.md)** — Dual-protocol server concurrency, authentication gates, RESP2 TCP protocol handling & CRLF guards, and HTTP JSON REST payload/binary handling.
- **[Vector Search Engine](arch/vector_engine.md)** — Pure-Go `FlatIndex` and `HNSWIndex` internals, unrolled math kernels, metadata filter predicates, dual-layer TTL, and atomic LSM persistence.
- **[Query Pipeline, Iterators, Caching & SDK Internals](arch/query_and_iterators.md)** — Multi-way `MergeIterator`, snapshot/TTL filtering, lazy `KVStream` pipelines, `tableCache`/LRU caching, and Python SDK RESP2 runtime mechanics.

---

## 2. Developer & Benchmark Guides (`notes/developer/`)

Contributor workflows, build automation, test suites, and hardware-accountable benchmarks:

- **[Developer Workflow & Release Automation](developer/workflow.md)** — Repository layout, `Makefile` targets (`build`, `wheel`, `release`, `test`, `clean`), testing hygiene, and GitHub Actions CI/PyPI release pipeline.
- **[Testing Strategy & Reproducible Benchmarks](developer/testing_and_benchmarks.md)** — Full Go & Python test matrix, observed benchmarks (`Intel(R) Core(TM) i7-8650U CPU @ 1.90GHz`, `16.0 GB RAM`), and reproduction commands.

---

## 3. End-User & Python SDK Guides (`notes/vern/`)

Practical guides for running VernKV on Linux and Windows across Go, CLI, REST/RESP2, and Python AI pipelines:

- **[Getting Started (Go, CLI & Server)](vern/getting_started.md)** — Plain-English overview, Linux & Windows installs, CLI quickstart, `curl` server examples, and embedding VernKV in Go.
- **[Python AI SDK (`vernkv`) Guide](vern/python_sdk.md)** — `pip` / `uv` setup, `VernKV.local()`, hybrid RAG (`VernKVStore`), `SemanticCache`, `ConversationMemory`, and 3-line embedders.
- **[Vault, Credentials & Live Configuration](vern/vault_credentials_config.md)** — `kv_vault/` layout, PBKDF2-HMAC-SHA256 & AES-256-GCM credentials, `VERNKV_MASTER_KEY` / `.vault.key`, `LOCK`, and `.config` tuning.
- **[Interactive CLI (`vernkv-cli`) Reference](vern/cli_reference.md)** — Complete REPL command reference (`OPEN`/`CLOSE`, `PUT`/`PUTEX`, `BATCH`/`END`, `SCAN`/`COUNT`, `DUMP`/`RESTORE`, `STATS`, `COMPACT`).
- **[Network Server & Vector API Reference](vern/server_and_vectors.md)** — Flags, authentication, every HTTP JSON REST & Redis RESP2 endpoint (`VADD`, `VSEARCH`, `VDEL`, `VINFO`), metrics, and filter operators.

---

## 4. Hands-On Test Walkthroughs (`notes/dev-test/`)

End-to-end manual walkthroughs designed for isolated local testing:

- **[Sandbox Engine, CLI & Server Walkthrough](dev-test/vern.md)** — Step-by-step isolated sandbox test for CLI, HTTP/RESP2 (zero Redis required), and Go benchmarks.
- **[Dedicated `uv` Python AI Workspace Guide](dev-test/vern_ai.md)** — Step-by-step standalone `uv` project with 6 runnable `.py` test scripts for KV, HNSW RAG, semantic cache, memory, server client, and speed benchmarks.
