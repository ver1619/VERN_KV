# Interactive CLI (`vernkv-cli`) Reference

`vernkv-cli` is an interactive REPL terminal for managing VernKV databases directly on disk—covering CRUD, TTL expiration, atomic batches, range/prefix scans, JSON backups, `.config` editing, credential management, and real-time operational dashboards.

---

## Launch

```bash
# Built binary:
./bin/vernkv-cli

# Or directly via Go:
go run ./cmd/vernkv-cli
```

Prompt states reflect your live session:
- `[VERN](offline)>` — No database open
- `[VERN](./my_db)>` — Database open
- `[VERN](./my_db | BATCH)>` — Active atomic `BATCH` collecting mutations
- `(VERN: EDITING .config) >` — Interactive `.config` line editor active

---

## 1. Session & Database Lifecycle

| Command | Syntax | Description |
|---|---|---|
| `OPEN` | `OPEN <path>` | Opens or creates a database directory (prompts for credentials if secured; respects `LOCK`). |
| `CLOSE` | `CLOSE` | Flushes handles, releases `LOCK`, and returns to offline mode. |
| `SHOW DB` | `SHOW DB` (or `SHOW DATABASES`) | Lists detected databases (folders with `MANIFEST` or `kv_vault`) in the current working directory. |
| `DELETE DB` | `DELETE DB <db_name>` | Deletes the entire database directory (challenges for password first if `kv_vault/.credentials` exists). |
| `CLEAR` | `CLEAR` | Clears the terminal screen and scrollback buffer. |
| `HELP` | `HELP` \| `HELP <command>` | Shows general help or detailed syntax/example for a command (e.g., `HELP .config`). |
| `EXIT` | `EXIT` | Safely closes any open database and exits `vernkv-cli`. |

---

## 2. Key-Value, TTL & Atomic Batch Commands

| Command | Syntax | Description |
|---|---|---|
| `PUT` | `PUT <key> <value>` | Inserts or updates a key (preserves spaces in `<value>`). Queues if inside `BATCH`. |
| `PUTEX` | `PUTEX <key> <value> <ttl_seconds>` | Inserts a key-value pair with automatic expiration in seconds (`ttl_seconds > 0`). |
| `GET` | `GET <k1> [k2 ...]` | Fetches a single key or multiple keys cleanly (prints `NOT FOUND` if absent or expired). |
| `DELETE` | `DELETE <k1> [k2 ...]` | Deletes one or more keys (commits multiple keys atomically in one `WriteBatch`). |
| `BATCH` | `BATCH` | Begins an atomic write transaction; `PUT`, `PUTEX`, and `DELETE` queue as `QUEUED`. |
| `END` | `END` | Atomically commits all queued `BATCH` operations to WAL + Memtable. |

Example:
```text
OPEN ./demo_db
PUT greeting Hello VernKV
PUTEX token:abc secret_session 120
BATCH
PUT user:1 Alice
PUT user:2 Bob
DELETE greeting
END
GET user:1 user:2 greeting
```

---

## 3. Range Scans, Prefix Scans & Counting

| Command | Syntax | Description |
|---|---|---|
| `SCAN` (Range) | `SCAN <keyN> <keyM> [-limit N] [-offset M]` | Lexicographical range scan from `<keyN>` up to `<keyM>`. |
| `SCAN` (Prefix) | `SCAN -pre <prefix> [-limit N] [-offset M]` | Fast index-backed prefix scan (auto-pages 20 rows at a time when no `-limit` is set). |
| `COUNT` | `COUNT` \| `COUNT -pre <prefix>` | Counts all live keys or keys matching `<prefix>` (excludes tombstones and expired TTL keys). |

Example:
```text
SCAN -pre user: -limit 50 -offset 0
SCAN user:1 user:9
COUNT -pre user:
```

---

## 4. Backup, Compaction & Operational Stats

| Command | Syntax | Description |
|---|---|---|
| `DUMP` | `DUMP <filepath>` | Exports all live key-value pairs to formatted JSON (`[{"key":"...","value":"..."}]`, `0600`). |
| `RESTORE` | `RESTORE <filepath>` | Loads key-value entries from a JSON dump atomically using a `WriteBatch`. |
| `COMPACT` | `COMPACT` | Schedules asynchronous background LSM-tree compaction across SSTable levels. |
| `STATS` | `STATS` \| `STATS --<section>` | Renders operational health dashboard. |

### `STATS` Sections (`STATS --<section>`)
- `--engine` — Uptime, state, WAL replay indicator
- `--operations` / `--ops` — Put, Get, Delete, Scan, Batch commits & ops
- `--wal` — Active segment, segment count, total WAL size, sync mode
- `--memory` / `--mem` — Memtable entries, size vs. flush threshold, flush count, Go runtime alloc
- `--storage` — Active `L0` count, total SSTables, disk size, compression codec
- `--cache` — Block cache hits, misses, usage vs. capacity, hit rate
- `--bloom` — Bloom filter hits, misses, hit rate
- `--ssts` — Per-level (`L0`–`L6`) file counts and byte totals
- `--compaction` / `--compact` — Completed compactions, active workers, queue status
- `--debug` — Next sequence number, next file number, block size, goroutines, heap/GC stats

---

## 5. Vault Credentials & `.config` Commands

- `SET user: <username>` / `SET passwd: <password>` — Configures per-DB encrypted credentials in `kv_vault/.credentials`.
- `VIEW .config` — Displays `kv_vault/.config` with syntax highlighting and line numbers.
- `EDIT .config` — Starts interactive `.config` edit buffer (`SET <line> <text>`, `ADD <text>`, `DEL <line>`, `SAVE .config`, `CANCEL .config`).
