# Network Server (`vernkv-server`) & Vector API Reference

`vernkv-server` exposes a single VernKV database simultaneously over **Redis RESP2 (TCP)** and **HTTP JSON REST**, enabling multi-client and multi-language access without multi-process lock conflicts.

---

## 1. Starting the Server & Flags

```bash
./bin/vernkv-server \
  -db ./database \
  -resp-addr 127.0.0.1:6379 \
  -http-addr 127.0.0.1:8080 \
  -sync=true
```

| Flag | Default | Description |
|---|---|---|
| `-db` | `./database` | Database directory path (creates `kv_vault/` and acquires `LOCK`). |
| `-resp-addr` | `127.0.0.1:6379` | RESP2 TCP listen address (`127.0.0.1:0` for ephemeral port; `""` disables RESP2). |
| `-http-addr` | `127.0.0.1:8080` | HTTP JSON listen address (`127.0.0.1:0` for ephemeral port; `""` disables HTTP). |
| `-sync` | `true` | `true` enables per-write `fsync`; `false` enables buffered high-throughput writes. |

On startup, `vernkv-server` recovers any persisted vector indexes (`vector.OpenStore`) and prints:
```text
VERNKV_READY resp=127.0.0.1:<port> http=127.0.0.1:<port>
```

---

## 2. Authentication Behavior

If `<db>/kv_vault/.credentials` is configured:
- **HTTP JSON:** All routes except `GET /health` require `Authorization: Basic ...` (`401 Unauthorized` otherwise).
- **RESP2 TCP:** `PING`, `AUTH`, and `QUIT` work before login; all other commands return `-NOAUTH Authentication required.` until `AUTH [username] <password>` succeeds with `+OK`.

---

## 3. HTTP JSON REST API (`16 MB` max request body)

### Health, Stats & Maintenance
| Method & Path | Description |
|---|---|
| `GET /health` | Returns `{"status":"ok"}` (unauthenticated health probe). |
| `GET /stats` | Returns JSON `query.DBStats` snapshot. |
| `POST /compact` | Schedules asynchronous LSM compaction (`202 Accepted`). |

### Key-Value, Batch & Scan
| Method & Path | Request / Query | Behavior |
|---|---|---|
| `GET /kv/{key}` | Optional `?encoding=base64` | Returns `{"key","value"}` for valid UTF-8, or `{"key","value_b64","encoding":"base64"}` for binary data (`404` if missing/expired). |
| `PUT /kv/{key}` | `{"value":"..."}` or `{"value_b64":"..."}`, optional `"ttl_seconds":N` | Stores UTF-8 text or base64 binary payload (`413` if exceeds body or key/value limits). |
| `DELETE /kv/{key}` | — | Deletes key (`200 OK`). |
| `POST /batch` | `{"ops":[{"op":"put"\|"delete","key":"...","value"\|"value_b64":...,"ttl_seconds":N}]}` | Commits all operations atomically in one `WriteBatch`. |
| `GET /scan` | `?prefix=...` or `?start=...&end=...`, `limit` (`<=10000`), `offset`, `encoding=base64` | Returns `{"count":N,"items":[...]}`. |

### Vector Search Endpoints
| Method & Path | Payload | Description |
|---|---|---|
| `GET /vectors` | — | Lists all vector indexes (`{"indexes":[{name,count,dim,metric,type}]}`). |
| `GET /vectors/{index}` | — | Returns index stats (`404` if index does not exist). |
| `POST /vectors/{index}/add` | `{"metric":"cosine\|dot\|l2","type":"flat\|hnsw","items":[{id,vector,meta,doc,ttl_seconds}]}` | Upserts batch (or single top-level `{id,vector,...}` item) atomically into LSM + vector index. |
| `POST /vectors/{index}/search` | `{"vector":[...],"top_k":5,"filter":{...},"include_doc":true,"include_meta":true}` | Similarity search sorted by descending score (`400` on dimension mismatch). |
| `DELETE /vectors/{index}/{id}` | — | Atomically removes vector, metadata, and document keys (`{"status":"ok","deleted":true\|false}`). |

---

## 4. Redis RESP2 TCP Commands

| Group | Command Syntax | Notes |
|---|---|---|
| **Session** | `PING [msg]`, `AUTH [user] <pass>`, `QUIT`, `COMMAND` | Standard connection & auth lifecycle. |
| **KV & TTL** | `SET <k> <v> [EX <sec> \| PX <ms>]`, `SETEX <k> <sec> <v>`, `GET <k>`, `MGET <k1> ...`, `DEL <k1> ...`, `EXISTS <k1> ...` | Binary-safe bulk strings (`[]byte`). |
| **Scans & Admin** | `KEYS <prefix*>`, `SCAN <cursor> [MATCH <prefix*>] [COUNT <n>]`, `DBSIZE`, `INFO`, `COMPACT` | `COUNT` capped at `10000`. |
| **Vector Upsert** | `VADD <index> <id> <vec> [METRIC cosine\|dot\|l2] [TYPE flat\|hnsw] [META <json>] [DOC <text>] [EX <sec>]` | `<vec>` accepts packed little-endian `float32` bytes **or** a JSON float array (`"[1,0,0]"`). |
| **Vector Search** | `VSEARCH <index> <vec> [TOP <k>] [FILTER <json>] [WITHMETA] [WITHDOC]` | Returns nested array `[[id, score, (meta_json), (doc)], ...]`. |
| **Vector Delete/Info** | `VDEL <index> <id>`, `VINFO [index]` | Returns `:1`/`:0` on `VDEL`; JSON stats on `VINFO`. |

---

## 5. Vector Metrics & Metadata Filter Reference

- **Metrics:**
  - `cosine` *(default)* — L2-normalized dot product (range `[-1, 1]`, higher = more similar)
  - `dot` / `ip` / `inner_product` — Raw dot product (higher = higher)
  - `l2` / `euclidean` — Negative squared Euclidean distance `-||a - b||^2` (higher / closer to `0` = closer)
- **Index Types:**
  - `flat` / `exact` *(default)* — Exact brute-force scan with 100% recall
  - `hnsw` — Pure-Go HNSW approximate graph (`M=16`, `efConstruction=200`, `efSearch=64`) with automatic exact filtered fallback
- **Filter Predicates (`filter` / `FILTER`):**
  - Exact equality: `{"source": "manual.pdf", "page": 3}`
  - Operators: `$eq`, `$ne`, `$in`, `$gt`, `$gte`, `$lt`, `$lte` (e.g. `{"page": {"$gte": 2, "$lte": 10}, "tag": {"$in": ["ai", "rag"]}}`)
