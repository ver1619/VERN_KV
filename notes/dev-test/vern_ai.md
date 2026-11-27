# VernKV AI (`v1.0.0.post1`) — Dedicated `uv` Project & Manual Test Guide

Complete step-by-step guide to create a **dedicated standalone Python repository** (`~/vern_ai_workspace`) managed with **`uv`**, organize individual `.py` test scripts for each Vern AI capability, and run them manually—with **no Redis installed** and **zero external Python dependencies required**.

---

## 0. Prerequisites

> [!IMPORTANT]
> **Windows Users:** Please execute this guide inside **Git Bash** (from [Git for Windows](https://gitforwindows.org/)) so Bash heredocs (`cat <<'EOF'`), `export`, and `mkdir -p` work out of the box. In Git Bash on Windows, replace `source "$SANDBOX/.venv/bin/activate"` with `source "$SANDBOX/.venv/Scripts/activate"`, or simply use `uv run ...` which handles activation automatically.

Check that you have **Go `1.25+`**, **Python `3.9+`**, **`uv`**, and **`curl`**:

```bash
go version
python3 --version
uv --version
curl --version | head -n 1
```

*(Don't have `uv` yet? Install in one command: `curl -LsSf https://astral.sh/uv/install.sh | sh`)*

---

## 1. Build the `vernkv v1.0.0.post1` Wheel (Inside `VERN_KV` Repo)

From the root of your `VERN_KV` repository:

```bash
export VERNKV_REPO="$(pwd)"
make wheel
ls -lh "$VERNKV_REPO/dist"/vernkv-1.0.0.post1-*.whl
```

This builds `vernkv-1.0.0.post1-py3-none-*.whl` with the compiled `vernkv-server` binary already bundled inside.

---

## 2. Create Your Dedicated `uv`-Managed AI Repository

Create a separate directory outside `VERN_KV` (for example `~/vern_ai_workspace`) and initialize it cleanly with **`uv`**:

```bash
mkdir -p ~/vern_ai_workspace/data
cd ~/vern_ai_workspace

# Initialize a fresh uv project (creates pyproject.toml, .python-version, etc.)
uv init --name vern-ai-workspace --no-readme
rm -f main.py hello.py

# Install vernkv v1.0.0.post1 wheel into this dedicated project
uv add "$VERNKV_REPO/dist"/vernkv-1.0.0.post1-*.whl
# (Tip: if you are actively editing sdk/python/ code, use editable install instead:
#  uv add --editable "$VERNKV_REPO/sdk/python")

# Verify installation & bundled vernkv-server binary
uv run python -c "import vernkv; print('vernkv ready:', vernkv.__all__)"
uv run vernkv-server -h
```

Your directory now looks like:
```text
~/vern_ai_workspace/
├── pyproject.toml
├── uv.lock
├── .venv/
└── data/          # Persistent local databases for your manual tests
```

---

## 3. Create & Run Individual `.py` Test Files Manually (`uv run`)

Create a shared helper module `embedder.py` (deterministic 4D vector helper so you can test offline with zero external ML libraries) plus 6 focused `.py` scripts inside `~/vern_ai_workspace/`.

### Helper: `embedder.py`

```bash
cat > ~/vern_ai_workspace/embedder.py <<'EOF'
import math


def toy_embed(texts: list[str]) -> list[list[float]]:
    """Zero-dependency 4D embedding helper for manual local tests."""
    vecs: list[list[float]] = []
    for t in texts:
        low = t.lower()
        v = [
            float("lsm" in low or "compaction" in low or "sstable" in low or "wal" in low),
            float("vector" in low or "rag" in low or "search" in low or "hnsw" in low),
            float("python" in low or "uv" in low or "wheel" in low or "vernkv" in low),
            float(len(low) % 7 + 1) * 0.05,
        ]
        norm = math.sqrt(sum(x * x for x in v)) or 1.0
        vecs.append([x / norm for x in v])
    return vecs
EOF
```

---

### Test 1: `01_kv_and_ttl.py` — Key-Value, Binary Blobs, Batch, Scan & TTL

```bash
cat > ~/vern_ai_workspace/01_kv_and_ttl.py <<'EOF'
import time
from vernkv import VernKV

DB_PATH = "./data/kv_test_db"

with VernKV.local(DB_PATH, sync_writes=False) as db:
    print("Health:", db.health())
    print("RESP2:", db.resp_addr, "| HTTP:", db.url)

    # Plain UTF-8 text & raw binary bytes
    db.put("app:version", "1.0.0")
    db.put("blob:weights", b"\x00\x01\xfe\xffbinary-payload")
    print("Text:", db.get("app:version"))
    print("Bytes:", db.get("blob:weights", as_bytes=True))

    # TTL expiration test (expires after 2s)
    db.put("session:temp", "short-lived", ttl_seconds=2)
    print("Before TTL:", db.get("session:temp"))
    time.sleep(2.2)
    print("After TTL :", db.get("session:temp"))

    # Atomic batch + prefix scan
    committed = db.batch([
        {"op": "put", "key": "user:1", "value": "Alice"},
        {"op": "put", "key": "user:2", "value": "Bob"},
    ])
    print("Batch committed:", committed)
    print("Prefix scan user:", db.scan(prefix="user:", limit=10))
EOF

uv run 01_kv_and_ttl.py
```

---

### Test 2: `02_hybrid_rag.py` — Pure-Go HNSW Hybrid RAG & Reopen Persistence

```bash
cat > ~/vern_ai_workspace/02_hybrid_rag.py <<'EOF'
from embedder import toy_embed
from vernkv import VernKV, VernKVStore

DB_PATH = "./data/rag_test_db"

# Session 1: ingest docs with metadata tags
with VernKV.local(DB_PATH, sync_writes=False) as db:
    store = VernKVStore(db, index="docs", embed_fn=toy_embed, index_type="hnsw")
    ids = store.add_texts(
        [
            "LSM compaction merges sorted SSTable levels cleanly.",
            "Vector search runs HNSW and exact flat scan in pure Go.",
            "Self-contained vernkv wheels install via uv with zero Go needed.",
        ],
        metadatas=[
            {"topic": "storage", "page": 1},
            {"topic": "ai", "page": 2},
            {"topic": "sdk", "page": 3},
        ],
        ids=["doc-1", "doc-2", "doc-3"],
    )
    print("Indexed IDs:", ids)

    hits = store.search(
        "pure Go HNSW vector search",
        top_k=3,
        filter={"topic": "ai", "page": {"$gte": 2}},
    )
    for h in hits:
        print(f"Hit id={h.id} score={h.score:.4f} meta={h.meta} doc={h.doc!r}")

# Session 2: reopen same directory to confirm LSM persistence
with VernKV.local(DB_PATH, sync_writes=False) as db2:
    print("Index info after restart:", db2.vinfo("docs"))
    hits2 = db2.vsearch("docs", toy_embed(["vector hnsw"])[0], top_k=1)
    print("Persisted top hit:", hits2[0].id, "|", hits2[0].doc)
EOF

uv run 02_hybrid_rag.py
```

---

### Test 3: `03_semantic_cache.py` — Semantic LLM Prompt Cache + TTL

```bash
cat > ~/vern_ai_workspace/03_semantic_cache.py <<'EOF'
import time
from embedder import toy_embed
from vernkv import SemanticCache, VernKV

DB_PATH = "./data/cache_test_db"

with VernKV.local(DB_PATH, sync_writes=False) as db:
    cache = SemanticCache(db, embed_fn=toy_embed, threshold=0.95, ttl_seconds=2)

    q1 = "Explain LSM compaction"
    print("Cold lookup:", cache.lookup(q1))

    cache.store(q1, "Compaction merges sorted SSTable runs and drops deleted keys.")
    q2 = "What is LSM SSTable compaction?"
    print("Warm semantic hit:", cache.lookup(q2))

    time.sleep(2.2)
    print("After 2s TTL expiry:", cache.lookup(q2))
EOF

uv run 03_semantic_cache.py
```

---

### Test 4: `04_conversation_memory.py` — Ordered Agent Chat History

```bash
cat > ~/vern_ai_workspace/04_conversation_memory.py <<'EOF'
from vernkv import ConversationMemory, VernKV

DB_PATH = "./data/memory_test_db"

with VernKV.local(DB_PATH, sync_writes=False) as db:
    mem = ConversationMemory(db, session_id="agent-thread-1", ttl_seconds=3600)
    mem.append("user", "What can VernKV store?")
    mem.append("assistant", "KV pairs, binary blobs, TTL entries, and vectors.")
    mem.append("user", "Does it need Redis?")
    mem.append("assistant", "No, VernKV runs its own HTTP & RESP2 server.")

    for turn in mem.messages(limit=20):
        print(f"[{turn['role']}] {turn['content']}")

    deleted = mem.clear()
    print("Cleared turns:", deleted, "| Remaining:", mem.messages())
EOF

uv run 04_conversation_memory.py
```

---

### Test 5: `05_vector_server_client.py` — Connect to a Running `vernkv-server` (No Redis Needed)

Run a persistent server in **Terminal 1** inside `~/vern_ai_workspace`:
```bash
cd ~/vern_ai_workspace
uv run vernkv-server -db ./data/server_db -resp-addr 127.0.0.1:6379 -http-addr 127.0.0.1:8080 -sync=false
```

In **Terminal 2**, test with both `curl` (HTTP JSON) and Python (`VernKV` over binary RESP2 port `6379`):

```bash
# HTTP JSON Vector test
curl -s -X POST http://127.0.0.1:8080/vectors/kb/add \
  -H 'Content-Type: application/json' \
  -d '{
    "metric": "cosine",
    "type": "hnsw",
    "items": [
      {"id": "c1", "vector": [1, 0, 0, 0], "meta": {"src": "docs"}, "doc": "VernKV engine"},
      {"id": "c2", "vector": [0.9, 0.2, 0, 0], "meta": {"src": "ai"}, "doc": "Pure-Go HNSW index"}
    ]
  }' && echo

curl -s -X POST http://127.0.0.1:8080/vectors/kb/search \
  -H 'Content-Type: application/json' \
  -d '{"vector":[1,0,0,0],"top_k":2,"include_doc":true,"include_meta":true}' && echo
```

Now create and run `05_vector_server_client.py` in Terminal 2:
```bash
cat > ~/vern_ai_workspace/05_vector_server_client.py <<'EOF'
from vernkv import VernKV

with VernKV("http://127.0.0.1:8080", resp_addr="127.0.0.1:6379") as db:
    db.vadd("kb", "resp-1", [1.0, 0.0, 0.0, 0.0], meta={"src": "resp"}, doc="Sent over packed RESP2", ttl_seconds=120)
    print("Search Hits:", db.vsearch("kb", [1.0, 0.0, 0.0, 0.0], top_k=3, filter={"src": "resp"}))
    print("Index Info :", db.vinfo("kb"))
    print("Deleted    :", db.vdel("kb", "resp-1"))
EOF

uv run 05_vector_server_client.py
```

*(Press `Ctrl+C` in Terminal 1 when finished.)*

---

### Test 6: `06_speed_benchmark.py` — Measure Binary RESP2 vs. HTTP JSON Throughput

```bash
cat > ~/vern_ai_workspace/06_speed_benchmark.py <<'EOF'
import random
import tempfile
import time
from vernkv import VernKV

rng = random.Random(42)
vecs = [[rng.uniform(-1, 1) for _ in range(384)] for _ in range(1000)]
items = [{"id": f"v{i}", "vector": v, "doc": "chunk text"} for i, v in enumerate(vecs)]
q = vecs[0]

with tempfile.TemporaryDirectory() as d:
    with VernKV.local(d, sync_writes=False, enable_resp=True) as resp_db:
        t0 = time.perf_counter()
        resp_db.vadd_batch("bench_resp", items, index_type="flat")
        t1 = time.perf_counter()
        for _ in range(100):
            resp_db.vsearch("bench_resp", q, top_k=5, include_doc=False, include_meta=False)
        t2 = time.perf_counter()

        with VernKV(resp_db.url) as http_db:
            t3 = time.perf_counter()
            http_db.vadd_batch("bench_http", items, index_type="flat")
            t4 = time.perf_counter()
            for _ in range(100):
                http_db.vsearch("bench_http", q, top_k=5, include_doc=False, include_meta=False)
            t5 = time.perf_counter()

        print(f"RESP2 binary: ingest_1k={(t1-t0)*1000:.1f}ms, search_100x={(t2-t1)*1000:.1f}ms ({(t2-t1)*10:.2f}ms/query)")
        print(f"HTTP JSON:    ingest_1k={(t4-t3)*1000:.1f}ms, search_100x={(t5-t4)*1000:.1f}ms ({(t5-t4)*10:.2f}ms/query)")
EOF

uv run 06_speed_benchmark.py
```

---

## 4. Swapping in Real Embedding Models (`uv add`)

Whenever you want real embeddings instead of `toy_embed`:

```bash
# Option A: Local CPU/GPU (SentenceTransformers)
cd ~/vern_ai_workspace
uv add sentence-transformers
# from sentence_transformers import SentenceTransformer
# model = SentenceTransformer("all-MiniLM-L6-v2")
# embed_fn = lambda texts: model.encode(texts, normalize_embeddings=True)

# Option B: OpenAI Embeddings
uv add openai
# from openai import OpenAI; client = OpenAI()
# embed_fn = lambda texts: [d.embedding for d in client.embeddings.create(model="text-embedding-3-small", input=texts).data]

# Option C: Ollama Local Embeddings
uv add ollama
# import ollama
# embed_fn = lambda texts: ollama.embed(model="nomic-embed-text", input=texts)["embeddings"]
```

---

## 5. Run Full Automated Go & SDK Test Suites (Back in `VERN_KV`)

```bash
cd "$VERNKV_REPO"
make test
make clean
```
