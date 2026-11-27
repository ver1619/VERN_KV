# Getting Started with VernKV (`v1.0.0.post1`)

VernKV combines a durable key-value database (like SQLite/RocksDB), a fast in-memory/TCP cache server (Redis RESP2 + HTTP REST), and a pure-Go vector search index into a **single portable executable** for **Linux and Windows**.

---

## How VernKV Works at a Glance

```mermaid
flowchart LR
    App["Your App (CLI / curl / Python vernkv / Go)"] -->|"RESP2 (:6379) or HTTP (:8080)"| Server["vernkv-server / engine.DB"]
    Server -->|"Append (crash safe)"| WAL["WAL (Disk)"]
    Server -->|"Fast RAM writes"| Mem["Memtable (RAM)"]
    Server -->|"Fast RAM similarity"| Vec["Vector Index (Flat / HNSW)"]
    Mem -->|"Flush at 4 MB"| SST["Sorted SSTables (L0..L6)"]
```

1. **Every write goes to the WAL + Memtable** so writes return quickly and survive crashes.
2. **When the Memtable reaches 4 MB**, VernKV flushes it to sorted, compressed SSTables on disk (`L0`–`L6`) and cleans up old logs.
3. **Every vector you insert** is saved inside the same database engine alongside its metadata and text chunk, while an in-memory index (`Flat` or `HNSW`) keeps similarity searches running in milliseconds.

---

## 1. Installing & Setting Up VernKV

> [!IMPORTANT]
> **Windows Users:** All Bash examples below assume **Git Bash** (installed via [Git for Windows](https://gitforwindows.org/)) so POSIX commands (`mkdir -p`, `./bin/...`, `curl`) work identically across Linux and Windows. Native PowerShell equivalents are also shown where paths or flags differ.

### Option A — Python SDK via PyPI (`pip` / `uv` — Zero Go Required)
```bash
pip install vernkv          # or: uv add vernkv

# Or launch the bundled vernkv-server directly without installing a project:
uvx --from vernkv vernkv-server -db ./my_db -http-addr 127.0.0.1:8080 -resp-addr 127.0.0.1:6379
```

### Option B — Download Prebuilt Binaries (No Go Required)
Download the **v1.0.0.post1** binary for your OS from GitHub Releases (`https://github.com/ver1619/VERN_KV/releases`):
- Linux: `vernkv-server-linux-amd64` / `vernkv-server-linux-arm64` (and `vernkv-cli-*`)
- Windows: `vernkv-server-windows-amd64.exe` (and `vernkv-cli-windows-amd64.exe`)

### Option C — Install via Go (`Go 1.25+`)
```bash
go install github.com/ver1619/VERN_KV/cmd/vernkv-server@v1.0.0.post1
go install github.com/ver1619/VERN_KV/cmd/vernkv-cli@v1.0.0.post1
```

### Option D — Build From a Cloned Repository
```bash
git clone https://github.com/ver1619/VERN_KV.git
cd VERN_KV
make build            # Linux/Git Bash with make -> bin/vernkv-server, bin/vernkv-cli
```

On Windows without `make` (Git Bash or PowerShell):
```powershell
go build -o vernkv-server.exe ./cmd/vernkv-server
go build -o vernkv-cli.exe ./cmd/vernkv-cli
```

---

## 2. Using the Interactive CLI (`vernkv-cli`)

Run `./bin/vernkv-cli` (or `.\vernkv-cli.exe` on Windows):

```text
OPEN ./my_db
PUT user:1 Alice
GET user:1
PUTEX session:1 token_xyz 60
BATCH
PUT item:a 1
PUT item:b 2
END
SCAN -pre item: -limit 10
COUNT -pre item:
STATS
DUMP ./backup.json
COMPACT
CLOSE
EXIT
```

To enable password protection on a database:
```text
OPEN ./my_db
SET user: admin
SET passwd: StrongPassword123!
CLOSE
```

---

## 3. Running & Testing the Network Server (`vernkv-server`)

Start the server (no external Redis installation required—`vernkv-server` implements RESP2 directly):

```bash
./bin/vernkv-server -db ./my_server_db -resp-addr 127.0.0.1:6379 -http-addr 127.0.0.1:8080
```

Test HTTP REST endpoints with `curl`:

```bash
# Health check
curl -s http://127.0.0.1:8080/health

# Store & read key with TTL
curl -s -X PUT http://127.0.0.1:8080/kv/user:1 -H 'Content-Type: application/json' -d '{"value":"Alice","ttl_seconds":300}'
curl -s http://127.0.0.1:8080/kv/user:1

# Prefix scan
curl -s "http://127.0.0.1:8080/scan?prefix=user:&limit=10"

# Add & search vectors
curl -s -X POST http://127.0.0.1:8080/vectors/kb/add \
  -H 'Content-Type: application/json' \
  -d '{"type":"hnsw","items":[{"id":"d1","vector":[1,0,0],"meta":{"src":"faq"},"doc":"Hello VernKV"}]}'

curl -s -X POST http://127.0.0.1:8080/vectors/kb/search \
  -H 'Content-Type: application/json' \
  -d '{"vector":[1,0,0],"top_k":3,"filter":{"src":"faq"},"include_doc":true,"include_meta":true}'
```

*(If credentials were enabled on `-db`, add `-u admin:<password>` to `curl` requests.)*

---

## 4. Embedding VernKV Directly in Go

```go
package main

import (
	"fmt"
	"github.com/ver1619/VERN_KV/engine"
	"github.com/ver1619/VERN_KV/vector"
)

func main() {
	db, err := engine.Open("./my_go_db")
	if err != nil {
		panic(err)
	}
	defer db.Close()

	_ = db.Put([]byte("hello"), []byte("world"))
	val, _ := db.Get([]byte("hello"))
	fmt.Println(string(val))

	vs, _ := vector.OpenStore(db)
	_ = vs.Upsert("docs", vector.IndexOptions{IndexType: vector.IndexHNSW, TypeSet: true}, []vector.Item{
		{ID: "doc1", Vector: []float32{1, 0, 0}, Doc: "Embedded pure-Go vector search"},
	})
	hits, _ := vs.Search("docs", vector.SearchRequest{Vector: []float32{1, 0, 0}, TopK: 1, IncludeDoc: true})
	fmt.Println(hits[0].ID, hits[0].Doc)
}
```
