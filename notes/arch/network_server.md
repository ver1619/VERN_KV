# Network Server Architecture (`server/`, `cmd/vernkv-server/`)

`vernkv-server` turns VernKV's embeddable storage engine into a multi-client, dual-protocol network service capable of serving **Redis RESP2** and **HTTP JSON REST** traffic concurrently over one shared database instance.

---

## 1. Server Topology & Concurrency

```mermaid
flowchart LR
    RESPClient["RESP2 Clients (Python SDK / redis-py)"]
    HTTPClient["HTTP Clients (curl / REST / HTTP fallback)"]
    RESPListener["RESP2 TCP Listener (:6379)"]
    HTTPListener["HTTP REST Listener (:8080)"]
    Auth["Auth Gate (AUTH / HTTP Basic)"]
    Engine["engine.DB & vector.Store"]

    RESPClient --> RESPListener
    HTTPClient --> HTTPListener
    RESPListener --> Auth
    HTTPListener --> Auth
    Auth --> Engine
```

- **Single DB Owner:** One server process opens `engine.DB` exclusively under `<dir>/LOCK`, loads `kv_vault` credentials, initializes the in-memory `vector.Store`, and binds both TCP listeners concurrently.
- **Ephemeral Port Discovery:** Binding `127.0.0.1:0` lets the OS pick free localhost ports and prints `VERNKV_READY resp=<addr> http=<addr>` immediately so managed local clients connect with zero polling delay.
- **Graceful Shutdown:** Stops accepting new connections, closes idle listeners, drains active HTTP/TCP handlers within context deadlines, and flushes/closes `engine.DB`.

---

## 2. Authentication & Security Boundaries

When `kv_vault/.credentials` exists, both protocols validate against the same PBKDF2-HMAC-SHA256 hash using constant-time verification:

- **HTTP Basic Auth:** Protects all routes except `GET /health` (returns `401 Unauthorized` with `WWW-Authenticate` header on failure).
- **RESP2 `AUTH`:** Allows `PING`, `AUTH [username] <password>`, and `QUIT` pre-authentication; rejects all other commands with `-NOAUTH Authentication required.`.

---

## 3. Redis RESP2 Wire Handler (`server/`)

Designed for high-throughput, binary-safe pipelining over persistent TCP sockets:

- **Protocol Limits:**
  - Maximum array arguments per command: `1024`
  - Maximum bulk payload size: `16 MB`
  - Maximum inline command line: `64 KB`
  - Idle read deadline per connection: `5 minutes`
- **Framing Safety:** Simple string (`+`) and error (`-`) responses strip `\r` and `\n` characters so malformed arguments or index names cannot inject synthetic RESP replies into the TCP stream.
- **TTL Bounds:** `EX` (seconds) and `PX` (milliseconds) reject non-positive durations and values exceeding `math.MaxInt64` nanosecond capacity.
- **Command Coverage:**
  - KV & Scan: `GET`, `MGET`, `SET [EX|PX]`, `SETEX`, `DEL`, `EXISTS`, `KEYS`, `SCAN`
  - Admin: `PING`, `AUTH`, `COMMAND`, `DBSIZE`, `INFO`, `COMPACT`, `QUIT`
  - Vectors: `VADD`, `VSEARCH`, `VDEL`, `VINFO`

---

## 4. HTTP JSON REST Handler (`server/`)

Built on Go's `net/http` `ServeMux` with explicit resource bounds:

- **Server Timeouts:** `ReadHeaderTimeout: 5s`, `ReadTimeout: 15s`, `WriteTimeout: 15s`, `IdleTimeout: 60s`.
- **Payload Enforcement:** Wraps request bodies with `http.MaxBytesReader` (`16 MB`), mapping `*http.MaxBytesError` directly to `413 Request Entity Too Large` and returning `400 Bad Request` for malformed JSON or invalid TTLs.
- **Binary-Safe Encoding:**
  - Writes accept either UTF-8 `value` or base64 `value_b64` (`PUT /kv/{key}`, `POST /batch`).
  - Reads (`GET /kv/{key}`, `GET /scan`) return UTF-8 `value` cleanly, or switch automatically to `value_b64` + `encoding: "base64"` whenever payloads contain non-UTF-8 bytes or `?encoding=base64` is requested.
- **Scan Guardrails:** `GET /scan` defaults `limit=100` and caps `limit <= 10000`.
