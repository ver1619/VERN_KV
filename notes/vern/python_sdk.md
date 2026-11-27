# Python AI SDK (`vernkv`) User Guide

The **`vernkv`** Python package gives Python & AI developers a **zero-dependency** local KV + Hybrid RAG + Semantic Cache + Conversation Memory database on **Linux and Windows**.

---

## 1. Installation & Setup (`pip`, `uv` & Local Source)

> [!IMPORTANT]
> **Windows Users:** Run all shell commands below inside **Git Bash** (from [Git for Windows](https://gitforwindows.org/)). On Git Bash, a Python virtualenv activates via `source .venv/Scripts/activate` (vs. `source .venv/bin/activate` on Linux); using `uv run ...` works seamlessly on both OSes without manual activation.

```bash
# 1. From PyPI (recommended — bundles vernkv-server, no Go compiler needed):
pip install vernkv
# or with uv:
uv add vernkv

# 2. Or build & install a self-contained wheel from a cloned repository:
git clone https://github.com/ver1619/VERN_KV.git && cd VERN_KV
python3 sdk/python/scripts/build_wheels.py --target host --out dist
uv pip install ./dist/vernkv-1.0.0.post1-*.whl     # or: pip install ./dist/vernkv-1.0.0.post1-*.whl

# 3. Or install editable directly from local checkout (requires Go 1.25+):
uv add --editable ./sdk/python               # or: pip install -e ./sdk/python
```

---

## 2. How `VernKV.local()` Works

```mermaid
sequenceDiagram
    participant Py as Python Script (vernkv)
    participant Srv as Bundled vernkv-server
    participant DB as Disk Storage (WAL + SSTables)

    Py->>Srv: Spawn with -http-addr 127.0.0.1:0 -resp-addr 127.0.0.1:0
    Srv-->>Py: VERNKV_READY resp=127.0.0.1:PORT1 http=127.0.0.1:PORT2
    Py->>Srv: PUT/GET/VADD/VSEARCH (packed float32 over TCP RESP2)
    Srv->>DB: Atomic WriteBatch & In-Memory Vector Search
    DB-->>Srv: Results
    Srv-->>Py: VectorHit / Value
    Py->>Srv: Shutdown signal on exit
```

- **Zero manual server setup:** `with VernKV.local("./my_db") as db:` starts a private `vernkv-server`, reads its bound ephemeral ports, uses binary RESP2 (`struct.pack` `float32`) for hot paths (`put`, `get`, `delete`, `vadd`, `vadd_batch`, `vsearch`, `vdel`), and stops the server cleanly when exiting the `with` block.
- **Fast local iteration:** Pass `sync_writes=False` when loading large test/RAG datasets locally; keep `sync_writes=True` (default) when per-write `fsync` durability is required.

---

## 3. Worked Practical Examples

### A. Key-Value, Binary Blobs, Batch, Prefix Scan & TTL

```python
from vernkv import VernKV

with VernKV.local("./data/kv_db", sync_writes=False) as db:
    db.put("user:1:role", "admin")
    db.put("model:state", b"\x00\x01\xfe\xffraw-bytes", ttl_seconds=3600)

    print(db.get("user:1:role"))                 # -> "admin"
    print(db.get("model:state", as_bytes=True))  # -> b"\x00\x01\xfe\xffraw-bytes"

    db.batch([
        {"op": "put", "key": "task:1", "value": "pending"},
        {"op": "put", "key": "task:2", "value": "done"},
    ])
    print(db.scan(prefix="task:", limit=10))
```

### B. Hybrid RAG (`VernKVStore`)

`VernKVStore` combines dense similarity search (`flat` or `hnsw`, `cosine`/`dot`/`l2`) with metadata filters (`$eq`, `$ne`, `$in`, `$gt`, `$gte`, `$lt`, `$lte`) and document text storage:

```python
from vernkv import VernKV, VernKVStore

with VernKV.local("./data/rag_db", sync_writes=False) as db:
    store = VernKVStore(db, index="docs", embed_fn=my_embed_fn, index_type="hnsw")
    store.add_texts(
        ["VernKV persists vectors atomically in SSTables."],
        metadatas=[{"source": "arch.md", "page": 1}],
        ids=["chunk-1"],
    )
    hits = store.search(
        "How are vectors stored?",
        top_k=5,
        filter={"source": "arch.md", "page": {"$gte": 1}},
    )
    for hit in hits:
        print(hit.id, hit.score, hit.meta, hit.doc)
```

### C. Semantic LLM Prompt Cache (`SemanticCache`)

Avoid redundant LLM API calls when similar questions arrive within a TTL window:

```python
from vernkv import VernKV, SemanticCache

with VernKV.local("./data/cache_db", sync_writes=False) as db:
    cache = SemanticCache(db, embed_fn=my_embed_fn, threshold=0.95, ttl_seconds=600)

    prompt = "Summarize WAL compaction in VernKV"
    answer = cache.lookup(prompt)
    if answer is None:
        answer = "WAL segments truncate once Memtables flush cleanly into SSTables."
        cache.store(prompt, answer)
```

### D. Ordered Agent Conversation Memory (`ConversationMemory`)

Persist sequential chat turns under timestamped keys (`<namespace>:<session_id>:<ts>:<seq>`):

```python
from vernkv import ConversationMemory, VernKV

with VernKV.local("./data/chat_db", sync_writes=False) as db:
    mem = ConversationMemory(db, session_id="thread-42", ttl_seconds=86400)
    mem.append("user", "Hello!")
    mem.append("assistant", "Hi, how can I help?")
    print(mem.messages(limit=50))
```

### E. Connecting to a Remote `vernkv-server`

```python
from vernkv import VernKV

with VernKV(
    "http://127.0.0.1:8080",
    resp_addr="127.0.0.1:6379",  # optional; enables fast binary RESP2
    username="admin",
    password="StrongPassword123!",
) as db:
    print(db.health())
```

---

## 4. Real Embedding Provider Snippets (3 Lines Each)

```python
# Local offline embeddings (pip install sentence-transformers)
from sentence_transformers import SentenceTransformer
model = SentenceTransformer("all-MiniLM-L6-v2")
embed_fn = lambda texts: model.encode(texts, normalize_embeddings=True)

# OpenAI embeddings (pip install openai)
from openai import OpenAI
client = OpenAI()
embed_fn = lambda texts: [d.embedding for d in client.embeddings.create(model="text-embedding-3-small", input=texts).data]

# Ollama local embeddings (pip install ollama)
import ollama
embed_fn = lambda texts: ollama.embed(model="nomic-embed-text", input=texts)["embeddings"]
```

---

## 5. Worked Standalone `uv` Project Environment

To test VernKV in your own standalone Python project directory:

```bash
mkdir ~/vern_ai_workspace && cd ~/vern_ai_workspace
uv init --name vern-ai-workspace --no-readme
uv add vernkv     # or: uv add /path/to/VERN_KV/dist/vernkv-1.0.0.post1-*.whl
uv run python -c "import vernkv; print(vernkv.__all__)"
```

See [notes/dev-test/vern_ai.md](../dev-test/vern_ai.md) for 6 complete runnable `.py` test scripts.
