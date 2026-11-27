"""Zero-dependency AI primitives built on top of Vern."""

from __future__ import annotations

import json
import time
import uuid
from typing import Any, Callable, Sequence

from .client import VectorHit, Vern, VernError

EmbedFn = Callable[[list[str]], Sequence[Sequence[float]]]


class VernKVStore:
    """Local hybrid RAG vector + metadata + document store backed by Vern."""

    def __init__(
        self,
        client: Vern,
        index: str = "documents",
        *,
        embed_fn: EmbedFn | None = None,
        metric: str = "cosine",
        index_type: str = "flat",
    ) -> None:
        self.client = client
        self.index = index
        self.embed_fn = embed_fn
        self.metric = metric
        self.index_type = index_type

    def add_texts(
        self,
        texts: Sequence[str],
        *,
        metadatas: Sequence[dict[str, Any] | None] | None = None,
        ids: Sequence[str] | None = None,
        vectors: Sequence[Sequence[float]] | None = None,
        ttl_seconds: int = 0,
    ) -> list[str]:
        text_list = list(texts)
        if not text_list:
            return []

        if vectors is None:
            if self.embed_fn is None:
                raise ValueError("either embed_fn or explicit vectors must be provided")
            vec_list = list(self.embed_fn(text_list))
        else:
            vec_list = list(vectors)

        if len(vec_list) != len(text_list):
            raise ValueError(f"vectors length ({len(vec_list)}) != texts length ({len(text_list)})")

        id_list = list(ids) if ids is not None else [str(uuid.uuid4()) for _ in text_list]
        if len(id_list) != len(text_list):
            raise ValueError(f"ids length ({len(id_list)}) != texts length ({len(text_list)})")

        if metadatas is not None and len(metadatas) != len(text_list):
            raise ValueError(f"metadatas length ({len(metadatas)}) != texts length ({len(text_list)})")

        items: list[dict[str, Any]] = []
        for i, text in enumerate(text_list):
            item: dict[str, Any] = {
                "id": id_list[i],
                "vector": vec_list[i],
                "doc": text,
            }
            if metadatas is not None and metadatas[i]:
                item["meta"] = metadatas[i]
            if ttl_seconds > 0:
                item["ttl_seconds"] = ttl_seconds
            items.append(item)

        self.client.vadd_batch(self.index, items, metric=self.metric, index_type=self.index_type)
        return id_list

    def search(
        self,
        query: str | Sequence[float],
        *,
        top_k: int = 5,
        filter: dict[str, Any] | None = None,
        include_doc: bool = True,
        include_meta: bool = True,
    ) -> list[VectorHit]:
        if isinstance(query, str):
            if self.embed_fn is None:
                raise ValueError("embed_fn is required when querying with raw text")
            vec = self.embed_fn([query])[0]
        else:
            vec = query

        try:
            return self.client.vsearch(
                self.index,
                vec,
                top_k=top_k,
                filter=filter,
                include_doc=include_doc,
                include_meta=include_meta,
            )
        except VernError as exc:
            if exc.status_code == 404:
                return []
            raise

    def delete(self, doc_id: str) -> bool:
        return self.client.vdel(self.index, doc_id)


class SemanticCache:
    """Similarity-based LLM prompt/response cache with automatic TTL expiry."""

    def __init__(
        self,
        client: Vern,
        *,
        embed_fn: EmbedFn,
        index: str = "llm_cache",
        threshold: float = 0.95,
        ttl_seconds: int = 3600,
    ) -> None:
        self.client = client
        self.embed_fn = embed_fn
        self.index = index
        self.threshold = threshold
        self.ttl_seconds = ttl_seconds

    def lookup(self, prompt: str, *, filter: dict[str, Any] | None = None) -> str | None:
        vec = self.embed_fn([prompt])[0]
        try:
            hits = self.client.vsearch(
                self.index,
                vec,
                top_k=1,
                filter=filter,
                include_doc=True,
                include_meta=False,
            )
        except VernError as exc:
            if exc.status_code == 404:
                return None
            raise
        if hits and hits[0].score >= self.threshold:
            return hits[0].doc
        return None

    def store(
        self,
        prompt: str,
        response: str,
        *,
        meta: dict[str, Any] | None = None,
        ttl_seconds: int | None = None,
    ) -> str:
        vec = self.embed_fn([prompt])[0]
        entry_id = str(uuid.uuid4())
        ttl = self.ttl_seconds if ttl_seconds is None else ttl_seconds
        self.client.vadd(
            self.index,
            entry_id,
            vec,
            meta=meta,
            doc=response,
            ttl_seconds=ttl,
            metric="cosine",
        )
        return entry_id


class ConversationMemory:
    """Chronologically ordered session/thread chat history stored by KV prefix."""

    def __init__(
        self,
        client: Vern,
        session_id: str,
        *,
        namespace: str = "chat",
        ttl_seconds: int = 0,
    ) -> None:
        self.client = client
        self.session_id = session_id
        self.prefix = f"{namespace}:{session_id}:"
        self.ttl_seconds = ttl_seconds
        self._seq = 0

    def append(self, role: str, content: str, *, meta: dict[str, Any] | None = None) -> str:
        self._seq += 1
        ts_ms = int(time.time() * 1000)
        key = f"{self.prefix}{ts_ms:016d}:{self._seq:06d}"
        record = {
            "role": role,
            "content": content,
            "ts_ms": ts_ms,
            "meta": meta or {},
        }
        self.client.put(key, json.dumps(record), ttl_seconds=self.ttl_seconds)
        return key

    def messages(self, *, limit: int = 100, offset: int = 0) -> list[dict[str, Any]]:
        rows = self.client.scan(prefix=self.prefix, limit=limit, offset=offset)
        out: list[dict[str, Any]] = []
        for _, raw in rows:
            assert isinstance(raw, str)
            out.append(json.loads(raw))
        return out

    def clear(self) -> int:
        rows = self.client.scan(prefix=self.prefix, limit=10000)
        if not rows:
            return 0
        ops = [{"op": "delete", "key": k} for k, _ in rows]
        return self.client.batch(ops)
