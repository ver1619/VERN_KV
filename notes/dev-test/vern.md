# VernKV (`v1.0.0.post1`) — Beginner End-to-End Sandbox Guide

Complete step-by-step guide to build, run, and test **VernKV `v1.0.0.post1`** (`github.com/ver1619/VERN_KV`) from scratch inside an isolated **sandbox folder**—without modifying or leaving any test files in the project root, and **without needing Redis installed**.

---

## 0. Before You Start

> [!IMPORTANT]
> **Windows Users:** Please run this walkthrough inside **Git Bash** (installed with [Git for Windows](https://gitforwindows.org/)) because all commands below use Linux/POSIX shell syntax (`export`, `mkdir -p`, `cat <<'EOF'`, `$HOME/...`). If `make` is not installed on Windows, replace the `make ... build` line in Step 1 with `go build -o "$SANDBOX/bin/vernkv-cli.exe" ./cmd/vernkv-cli` and `go build -o "$SANDBOX/bin/vernkv-server.exe" ./cmd/vernkv-server`.

Check that you have **Go `1.25+`**, **`curl`**, and **`python3`** (used below to test TCP RESP2 without needing `redis-cli`):

```bash
go version
curl --version | head -n 1
python3 --version
```

> **Do I need Redis installed?**  
> **No.** `vernkv-server` *is* the database server and speaks the Redis RESP2 protocol on port `6379`. You can test everything using `curl`, `./bin/vernkv-cli`, and built-in `python3`. (Optional `redis-tools` install instructions are in Section 3C if you specifically want `redis-cli`.)

---

## 1. Create a Clean Sandbox Folder & Build Binaries

Run these commands from the **repository root** (`/path/to/vernkv`). Everything built or stored will live inside **`~/vern_sandbox`**:

```bash
export REPO_DIR="$(pwd)"
export SANDBOX="$HOME/vern_sandbox"
mkdir -p "$SANDBOX/bin"

# Verify Go code compiles cleanly before building
go build ./...
go vet ./...

# Build standalone binaries directly into your sandbox (keeps repo root clean)
make BINARY_DIR="$SANDBOX/bin" build

# Switch into the sandbox folder for all testing
cd "$SANDBOX"
```

Verify you are inside `$SANDBOX`:
```bash
pwd && ls -la "$SANDBOX/bin"
```

---

## 2. Test the Interactive CLI (`vernkv-cli`) Inside Your Sandbox

Launch the CLI from `$SANDBOX`:

```bash
./bin/vernkv-cli
```

You will see the prompt `[VERN](offline)>`. Type these commands in order:

### A. Create a Database, Write Keys, Read Keys & TTL
```text
OPEN ./my_cli_db
PUT user:1001 Alice Smith
GET user:1001
PUTEX session:999 temp_token 30
GET session:999
DELETE user:1001
GET user:1001
```
*(Wait >30 seconds and run `GET session:999` again to see `NOT FOUND` after expiration.)*

### B. Atomic Write Batch & Scans
```text
BATCH
PUT item:001 alpha
PUT item:002 beta
PUT item:003 gamma
PUTEX item:temp expires_soon 60
END

SCAN -pre item: -limit 10 -offset 0
SCAN item:001 item:003 -limit 5
COUNT -pre item:
COUNT
```

### C. JSON Backup (`DUMP` / `RESTORE`), Stats & Compaction
```text
DUMP ./backup.json
DELETE item:001 item:002
COUNT -pre item:
RESTORE ./backup.json
COUNT -pre item:

STATS
STATS --wal
STATS --storage
STATS --debug
COMPACT
```

### D. Vault Credentials & Live `.config` Editing
```text
SET user: admin
SET passwd: MyStrongPassword123!

VIEW .config
EDIT .config
SET 5 Sync Mode = buffered
VIEW .config
SAVE .config

SHOW DB
CLOSE
```

Re-open `./my_cli_db` to verify password authentication + per-process DB locking, then clean it up:
```text
OPEN ./my_cli_db
DELETE DB ./my_cli_db
EXIT
```

> **Vault Key Tip:** By default, Vern generates a random `0600` key in `./my_cli_db/kv_vault/.vault.key`. For deployments, you can override it with an environment variable before launching CLI/server:
> ```bash
> export VERNKV_MASTER_KEY="your-secret-vault-passphrase"
> ```

---

## 3. Test the Network Server (`vernkv-server`) — No Redis Needed

Open **two terminal windows**. Both work inside `$SANDBOX`.

### Terminal 1 — Start `vernkv-server`

```bash
cd "$HOME/vern_sandbox"
./bin/vernkv-server \
  -db ./server_db \
  -resp-addr 127.0.0.1:6379 \
  -http-addr 127.0.0.1:8080 \
  -sync=true
```

Leave Terminal 1 running. You should see:
`VERNKV_READY resp=127.0.0.1:6379 http=127.0.0.1:8080`

- `-db` — where data, WAL, and `kv_vault` live (inside your sandbox!)
- `-resp-addr` — TCP address for Redis RESP2 protocol (set `""` to disable)
- `-http-addr` — HTTP address for JSON REST API (set `""` to disable)
- `-sync` — `true` (per-write `fsync` durability) or `false` (buffered max throughput)

---

### Terminal 2A — Test HTTP JSON REST API (`curl`)

*(If you enabled password auth on `./server_db` via the CLI first, add `-u admin:MyStrongPassword123!` to every `curl` call except `/health`.)*

```bash
# 1. Health & Engine Stats
curl -s http://127.0.0.1:8080/health && echo
curl -s http://127.0.0.1:8080/stats && echo

# 2. Put text (with optional TTL) & Get
curl -s -X PUT http://127.0.0.1:8080/kv/user:1 \
  -H 'Content-Type: application/json' \
  -d '{"value":"Alice","ttl_seconds":300}' && echo

curl -s http://127.0.0.1:8080/kv/user:1 && echo

# 3. Put raw binary bytes safely via base64 (value_b64)
curl -s -X PUT http://127.0.0.1:8080/kv/bin:1 \
  -H 'Content-Type: application/json' \
  -d '{"value_b64":"AAEC//4="}' && echo

curl -s "http://127.0.0.1:8080/kv/bin:1?encoding=base64" && echo

# 4. Atomic multi-op Batch Write
curl -s -X POST http://127.0.0.1:8080/batch \
  -H 'Content-Type: application/json' \
  -d '{"ops":[
    {"op":"put","key":"acct:1","value":"100"},
    {"op":"put","key":"acct:2","value":"200","ttl_seconds":120},
    {"op":"delete","key":"user:1"}
  ]}' && echo

# 5. Prefix & Range Scans (limit max 10000)
curl -s "http://127.0.0.1:8080/scan?prefix=acct:&limit=10&offset=0" && echo
curl -s "http://127.0.0.1:8080/scan?start=acct:1&end=acct:9&limit=10" && echo

# 6. Delete key & trigger background compaction
curl -s -X DELETE http://127.0.0.1:8080/kv/acct:1 && echo
curl -s -X POST http://127.0.0.1:8080/compact && echo
```

---

### Terminal 2B — Test RESP2 TCP Protocol Without Redis Installed (`python3` stdlib)

Run this zero-dependency Python script in Terminal 2 to talk directly to port `6379` using raw RESP2:

```bash
python3 - <<'EOF'
import socket

def cmd(sock, *parts):
    payload = b"".join([f"*{len(parts)}\r\n".encode()] + [
        f"${len(b)}\r\n".encode() + b + b"\r\n"
        for b in (p if isinstance(p, bytes) else str(p).encode() for p in parts)
    ])
    sock.sendall(payload)
    return sock.recv(4096).decode("utf-8", errors="replace").strip()

with socket.create_connection(("127.0.0.1", 6379), timeout=5) as s:
    # If auth enabled on server_db, uncomment:
    # print("AUTH:", cmd(s, "AUTH", "admin", "MyStrongPassword123!"))
    print("PING:  ", cmd(s, "PING"))
    print("SET:   ", cmd(s, "SET", "resp:k1", "hello from resp2"))
    print("SETEX: ", cmd(s, "SETEX", "resp:ttl", "60", "temp"))
    print("GET:   ", cmd(s, "GET", "resp:k1"))
    print("MGET:  ", cmd(s, "MGET", "resp:k1", "resp:ttl", "missing"))
    print("EXISTS:", cmd(s, "EXISTS", "resp:k1", "resp:ttl"))
    print("KEYS:  ", cmd(s, "KEYS", "resp:*"))
    print("DBSIZE:", cmd(s, "DBSIZE"))
    print("DEL:   ", cmd(s, "DEL", "resp:k1"))
    print("COMPACT:", cmd(s, "COMPACT"))
EOF
```

*(When done testing the server, press `Ctrl+C` in Terminal 1 to flush and close cleanly.)*

---

### Optional C — If You Prefer Installing `redis-cli` Later

Only needed if you want to type interactive `redis-cli` commands in your terminal (`redis-server` is **not** needed):

```bash
# Ubuntu / Debian (client only, avoids port 6379 conflict):
sudo apt update && sudo apt install -y redis-tools

# Then test:
redis-cli -h 127.0.0.1 -p 6379 PING
redis-cli -h 127.0.0.1 -p 6379 SET k1 "hello" EX 30
redis-cli -h 127.0.0.1 -p 6379 GET k1
redis-cli -h 127.0.0.1 -p 6379 INFO
```

---

## 4. Run Throughput & Latency Speed Tests (No External Tools Needed)

Run VernKV's built-in engine benchmarks from your repository root (uses temporary test directories automatically, leaving both the repo and your sandbox clean):

```bash
cd "$REPO_DIR"
go test -run=^$ -bench='BenchmarkPut$|BenchmarkPutSync|BenchmarkGroupCommitParallelSync|BenchmarkBatchPut100|BenchmarkGet$|BenchmarkScanAll|BenchmarkPrefixScan' -benchmem -benchtime=1s ./engine/...
```

What each benchmark measures:
- `BenchmarkPut` — buffered WAL + Memtable single-key write latency
- `BenchmarkPutSync` — per-write `fsync` write latency
- `BenchmarkGroupCommitParallelSync` — batched multi-writer `fsync` group commit
- `BenchmarkBatchPut100` — 100-entry atomic `WriteBatch` commit throughput
- `BenchmarkGet` / `BenchmarkScanAll` / `BenchmarkPrefixScan` — read & scan speed

---

## 5. Run Full Automated Go Tests & Benchmarks

Go tests use `t.TempDir()` / `b.TempDir()` automatically and leave the repo clean:

```bash
cd "$REPO_DIR"

# Static checks & full test suite across all packages
go vet ./...
go test -count=1 -timeout 300s ./...

# Run individual focused suites
go test -v -run TestOpenLockContention ./engine/...
go test -v ./server/...
go test -v ./tests/crash/... ./tests/determinism/... ./tests/integration/...

# Run benchmarks
go test -run=^$ -bench=. -benchmem ./memtable/... ./wal/... ./sstable/... ./manifest/... ./server/...
go test -run=^$ -bench=. -benchmem -benchtime=1s ./engine/...
```

---

## 6. Clean Up Everything

When you finish testing:

```bash
rm -rf "$HOME/vern_sandbox"
```
