"""End-to-end tests for the ultra-minimal `vernkv` Python SDK (RESP2 binary + HTTP fallback)."""

from __future__ import annotations

import importlib.metadata
import math
import tempfile
import unittest

from vernkv import ConversationMemory, SemanticCache, Vern, VernError, VernKV, VernKVStore


def _toy_embed(texts: list[str]) -> list[list[float]]:
    vecs: list[list[float]] = []
    for text in texts:
        low = text.lower()
        v = [
            float("lsm" in low or "database" in low or "compaction" in low),
            float("vector" in low or "rag" in low or "semantic" in low),
            float("python" in low or "uv" in low or "pip" in low),
            float(len(low) % 7 + 1) * 0.05,
        ]
        norm = math.sqrt(sum(x * x for x in v)) or 1.0
        vecs.append([x / norm for x in v])
    return vecs


class VernKVSDKTests(unittest.TestCase):
    def test_zero_dependencies_metadata(self) -> None:
        self.assertIs(Vern, VernKV)
        meta = importlib.metadata.metadata("vernkv")
        runtime_deps = [r for r in (meta.get_all("Requires-Dist") or []) if "extra ==" not in r]
        self.assertEqual(runtime_deps, [])

    def test_resp_binary_fast_path_and_http_fallback(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            with VernKV.local(tmpdir, sync_writes=False) as db:
                self.assertEqual(db.health()["status"], "ok")
                self.assertIsNotNone(db.resp_addr)

                db.put("greeting", "hello vernkv")
                self.assertEqual(db.get("greeting"), "hello vernkv")

                raw_blob = b"\x00\x01\xfe\xffvern-bin"
                db.put("blob:1", raw_blob)
                self.assertEqual(db.get("blob:1", as_bytes=True), raw_blob)

                db.put("ephemeral", "temp", ttl_seconds=60)
                self.assertEqual(db.get("ephemeral"), "temp")
                db.delete("ephemeral")
                self.assertIsNone(db.get("ephemeral"))

                committed = db.batch([
                    {"op": "put", "key": "item:1", "value": "one"},
                    {"op": "put", "key": "item:2", "value": b"\x80\x81"},
                ])
                self.assertEqual(committed, 2)
                self.assertEqual(
                    db.scan(prefix="item:", as_bytes=True),
                    [("item:1", b"one"), ("item:2", b"\x80\x81")],
                )

                store = VernKVStore(db, index="kb", embed_fn=_toy_embed, index_type="hnsw")
                self.assertEqual(store.search("empty index yet"), [])

                ids = store.add_texts(
                    [
                        "LSM compaction merges SSTable levels.",
                        "Vector RAG indexes embeddings cleanly.",
                        "Python uv packaging installs wheels quickly.",
                    ],
                    metadatas=[
                        {"topic": "storage", "page": 1},
                        {"topic": "ai", "page": 2},
                        {"topic": "packaging", "page": 3},
                    ],
                    ids=["d1", "d2", "d3"],
                )
                self.assertEqual(ids, ["d1", "d2", "d3"])

                hits = store.search("semantic vector rag", top_k=2, filter={"topic": "ai"})
                self.assertEqual(len(hits), 1)
                self.assertEqual(hits[0].id, "d2")
                self.assertIn("Vector RAG", hits[0].doc)
                self.assertEqual(hits[0].meta["page"], 2)

                cache = SemanticCache(db, embed_fn=_toy_embed, threshold=0.95, ttl_seconds=60)
                self.assertIsNone(cache.lookup("Explain LSM compaction"))
                cache.store("Explain LSM compaction", "Compaction merges sorted runs.")
                self.assertEqual(cache.lookup("What is LSM database compaction?"), "Compaction merges sorted runs.")

                mem = ConversationMemory(db, session_id="s1")
                mem.append("user", "hi")
                mem.append("assistant", "hello!")
                msgs = mem.messages()
                self.assertEqual([m["role"] for m in msgs], ["user", "assistant"])
                self.assertEqual(mem.clear(), 2)

                with VernKV(db.url) as http_db:
                    self.assertEqual(http_db.get("greeting"), "hello vernkv")
                    self.assertEqual(http_db.get("blob:1", as_bytes=True), raw_blob)
                    http_hits = http_db.vsearch("kb", _toy_embed(["vector rag"])[0], top_k=1)
                    self.assertEqual(len(http_hits), 1)
                    self.assertEqual(http_hits[0].id, "d2")
                    with self.assertRaises(VernError):
                        http_db.vadd("kb", "bad_dim", [1.0, 2.0])

            with VernKV.local(tmpdir, sync_writes=False) as db2:
                self.assertEqual(db2.get("greeting"), "hello vernkv")
                hits2 = db2.vsearch("kb", _toy_embed(["vector rag"])[0], top_k=1)
                self.assertEqual(len(hits2), 1)
                self.assertEqual(hits2[0].id, "d2")
                self.assertTrue(db2.vdel("kb", "d2"))
                self.assertFalse(db2.vdel("kb", "d2"))


if __name__ == "__main__":
    unittest.main()
