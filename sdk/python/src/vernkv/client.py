"""Core Vern client with zero-dep RESP2 binary fast path & HTTP fallback."""

from __future__ import annotations

import base64
import http.client
import json
import os
import re
import signal
import socket
import struct
import subprocess
import sys
import threading
import urllib.parse
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Sequence

from ._binary import resolve_server_binary

_READY_RE = re.compile(r"VERNKV_READY\s+resp=(\S*)\s+http=(\S+)")
_MAX_HTTP_BATCH_BYTES = 8 * 1024 * 1024
_MAX_RESP_PIPELINE_ITEMS = 256
_MAX_RESP_PIPELINE_BYTES = 4 * 1024 * 1024


class VernError(RuntimeError):
    """Raised when Vern returns an API error or server lifecycle fails."""

    def __init__(self, message: str, status_code: int | None = None) -> None:
        super().__init__(message)
        self.status_code = status_code


VernKVError = VernError


class _RESPServerError(VernError):
    """Error frame returned by the RESP2 server (stream remains synchronized)."""


@dataclass(frozen=True)
class VectorHit:
    """Single vector similarity search result."""

    id: str
    score: float
    meta: dict[str, Any] = field(default_factory=dict)
    doc: str = ""


class _RESPConn:
    """Persistent, TCP_NODELAY RESP2 connection using Python stdlib sockets."""

    def __init__(
        self,
        host: str,
        port: int,
        timeout: float,
        username: str | None = None,
        password: str | None = None,
    ) -> None:
        self._sock = socket.create_connection((host, port), timeout=timeout)
        try:
            self._sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            self._rfile = self._sock.makefile("rb", buffering=65536)
            if password is not None:
                args: list[str | bytes] = ["AUTH", username, password] if username else ["AUTH", password]
                self.execute(*args)
        except Exception:
            self.close()
            raise

    def close(self) -> None:
        rfile = getattr(self, "_rfile", None)
        if rfile is not None:
            try:
                rfile.close()
            except Exception:
                pass
            self._rfile = None
        sock = getattr(self, "_sock", None)
        if sock is not None:
            try:
                sock.close()
            except Exception:
                pass
            self._sock = None

    def execute(self, *args: str | bytes) -> Any:
        return self.pipeline([args])[0]

    def pipeline(self, cmds: Sequence[Sequence[str | bytes]]) -> list[Any]:
        if not cmds:
            return []
        payload = b"".join(_encode_resp_cmd(cmd) for cmd in cmds)
        self._sock.sendall(payload)

        results: list[Any] = [None] * len(cmds)
        first_server_err: _RESPServerError | None = None
        for idx in range(len(cmds)):
            try:
                results[idx] = _read_resp_reply(self._rfile)
            except _RESPServerError as exc:
                if first_server_err is None:
                    first_server_err = exc
        if first_server_err is not None:
            raise first_server_err
        return results


class Vern:
    """Thread-safe Vern client using binary RESP2 TCP when available and HTTP JSON fallback."""

    def __init__(
        self,
        url: str = "http://127.0.0.1:8080",
        *,
        resp_addr: str | None = None,
        username: str | None = None,
        password: str | None = None,
        timeout: float = 15.0,
        _proc: subprocess.Popen[str] | None = None,
    ) -> None:
        parsed = urllib.parse.urlparse(url)
        if parsed.scheme not in ("http", "https") or not parsed.hostname:
            raise ValueError(f"invalid Vern URL: {url!r}")

        self.url = url.rstrip("/")
        self.resp_addr = resp_addr or None
        self._resp_host: str | None = None
        self._resp_port: int | None = None
        if self.resp_addr:
            rhost, rport = self.resp_addr.rsplit(":", 1)
            self._resp_host = rhost
            self._resp_port = int(rport)

        self._scheme = parsed.scheme
        self._host = parsed.hostname
        self._port = parsed.port or (443 if self._scheme == "https" else 80)
        self._base_path = parsed.path.rstrip("/")
        self._username = username
        self._password = password
        self._timeout = timeout
        self._proc = _proc
        self._closed = False
        self._local = threading.local()
        self._conns_mu = threading.Lock()
        self._open_http_conns: set[http.client.HTTPConnection] = set()
        self._open_resp_conns: set[_RESPConn] = set()

        self._auth_header: str | None = None
        if password is not None:
            user = username or ""
            token = base64.b64encode(f"{user}:{password}".encode("utf-8")).decode("ascii")
            self._auth_header = f"Basic {token}"

    @classmethod
    def local(
        cls,
        db_path: str | os.PathLike[str] = "./vern_data",
        *,
        sync_writes: bool = True,
        enable_resp: bool = True,
        username: str | None = None,
        password: str | None = None,
        server_bin: str | os.PathLike[str] | None = None,
        startup_timeout: float = 10.0,
        request_timeout: float = 15.0,
    ) -> Vern:
        """Start an isolated local vernkv-server on ephemeral localhost ports and return a client."""
        binary = resolve_server_binary(server_bin)
        db_dir = Path(db_path).expanduser().resolve()
        db_dir.mkdir(parents=True, exist_ok=True)

        cmd = [
            str(binary),
            "-db",
            str(db_dir),
            "-resp-addr",
            "127.0.0.1:0" if enable_resp else "",
            "-http-addr",
            "127.0.0.1:0",
            f"-sync={'true' if sync_writes else 'false'}",
        ]
        proc = subprocess.Popen(
            cmd,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            bufsize=1,
        )

        http_addr: str | None = None
        bound_resp_addr: str | None = None
        ready_err: list[str] = []

        def _wait_ready() -> None:
            nonlocal http_addr, bound_resp_addr
            assert proc.stdout is not None
            for line in proc.stdout:
                m = _READY_RE.search(line)
                if m:
                    bound_resp_addr = m.group(1) or None
                    http_addr = m.group(2)
                    break

        t = threading.Thread(target=_wait_ready, daemon=True)
        t.start()
        t.join(timeout=startup_timeout)

        if http_addr is None:
            if proc.stderr is not None:
                try:
                    if proc.poll() is not None:
                        ready_err.append(proc.stderr.read())
                except Exception:
                    pass
            _terminate_proc(proc)
            detail = f": {''.join(ready_err).strip()}" if ready_err else ""
            raise VernError(f"vernkv-server failed to start within {startup_timeout}s{detail}")

        for stream in (proc.stdout, proc.stderr):
            if stream is not None:
                threading.Thread(target=_drain_stream, args=(stream,), daemon=True).start()

        return cls(
            f"http://{http_addr}",
            resp_addr=bound_resp_addr,
            username=username,
            password=password,
            timeout=request_timeout,
            _proc=proc,
        )

    def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        with self._conns_mu:
            http_conns = list(self._open_http_conns)
            resp_conns = list(self._open_resp_conns)
            self._open_http_conns.clear()
            self._open_resp_conns.clear()
        for hc in http_conns:
            try:
                hc.close()
            except Exception:
                pass
        for rc in resp_conns:
            rc.close()
        self._local.http_conn = None
        self._local.resp_conn = None
        if self._proc is not None:
            _terminate_proc(self._proc)
            self._proc = None

    def __enter__(self) -> Vern:
        return self

    def __exit__(self, *_: Any) -> None:
        self.close()

    def _get_http_conn(self) -> http.client.HTTPConnection:
        conn = getattr(self._local, "http_conn", None)
        if conn is None:
            if self._scheme == "https":
                conn = http.client.HTTPSConnection(self._host, self._port, timeout=self._timeout)
            else:
                conn = http.client.HTTPConnection(self._host, self._port, timeout=self._timeout)
            self._local.http_conn = conn
            with self._conns_mu:
                self._open_http_conns.add(conn)
        return conn

    def _get_resp_conn(self) -> _RESPConn:
        assert self._resp_host is not None and self._resp_port is not None
        conn = getattr(self._local, "resp_conn", None)
        if conn is None:
            conn = _RESPConn(
                self._resp_host,
                self._resp_port,
                self._timeout,
                username=self._username,
                password=self._password,
            )
            self._local.resp_conn = conn
            with self._conns_mu:
                self._open_resp_conns.add(conn)
        return conn

    def _drop_resp_conn(self, conn: _RESPConn) -> None:
        with self._conns_mu:
            self._open_resp_conns.discard(conn)
        conn.close()
        if getattr(self._local, "resp_conn", None) is conn:
            self._local.resp_conn = None

    def _resp_pipeline(self, cmds: Sequence[Sequence[str | bytes]]) -> list[Any]:
        if self._closed:
            raise VernError("Vern client is closed")
        last_exc: Exception | None = None
        for attempt in range(2):
            conn = self._get_resp_conn()
            try:
                return conn.pipeline(cmds)
            except _RESPServerError:
                raise
            except (OSError, EOFError, VernError) as exc:
                last_exc = exc
                self._drop_resp_conn(conn)
                if attempt == 1:
                    raise VernError(f"RESP command failed: {exc}") from exc
        raise VernError(f"RESP command failed: {last_exc}")

    def _resp_exec(self, *args: str | bytes) -> Any:
        return self._resp_pipeline([args])[0]

    def _request(
        self,
        method: str,
        path: str,
        body_obj: Any = None,
        *,
        allow_404: bool = False,
    ) -> tuple[int, Any]:
        if self._closed:
            raise VernError("Vern client is closed")

        raw_body: bytes | None = None
        headers: dict[str, str] = {}
        if body_obj is not None:
            raw_body = json.dumps(body_obj, separators=(",", ":")).encode("utf-8")
            headers["Content-Type"] = "application/json"
        if self._auth_header is not None:
            headers["Authorization"] = self._auth_header

        full_path = f"{self._base_path}{path}"
        last_exc: Exception | None = None

        for attempt in range(2):
            conn = self._get_http_conn()
            try:
                conn.request(method, full_path, body=raw_body, headers=headers)
                resp = conn.getresponse()
                data = resp.read()
                parsed = json.loads(data.decode("utf-8")) if data else None
                if resp.status == 404 and allow_404:
                    return 404, parsed
                if resp.status >= 400:
                    msg = parsed.get("error") if isinstance(parsed, dict) else data.decode("utf-8", "replace")
                    raise VernError(msg or f"HTTP {resp.status}", status_code=resp.status)
                return resp.status, parsed
            except (http.client.HTTPException, OSError) as exc:
                last_exc = exc
                with self._conns_mu:
                    self._open_http_conns.discard(conn)
                try:
                    conn.close()
                except Exception:
                    pass
                self._local.http_conn = None
                if attempt == 1:
                    raise VernError(f"request {method} {path} failed: {exc}") from exc

        raise VernError(f"request {method} {path} failed: {last_exc}")

    # --- Health / Admin ---

    def health(self) -> dict[str, Any]:
        _, data = self._request("GET", "/health")
        return data

    def stats(self) -> dict[str, Any]:
        _, data = self._request("GET", "/stats")
        return data

    def compact(self) -> dict[str, Any]:
        _, data = self._request("POST", "/compact")
        return data

    # --- KV Operations (binary RESP2 when available, HTTP fallback otherwise) ---

    def put(self, key: str, value: str | bytes, ttl_seconds: int = 0) -> None:
        if self._resp_host is not None:
            raw = bytes(value) if isinstance(value, (bytes, bytearray, memoryview)) else value.encode("utf-8")
            if ttl_seconds > 0:
                self._resp_exec("SET", key, raw, "EX", str(int(ttl_seconds)))
            else:
                self._resp_exec("SET", key, raw)
            return

        payload: dict[str, Any] = {}
        if isinstance(value, (bytes, bytearray, memoryview)):
            payload["value_b64"] = base64.b64encode(bytes(value)).decode("ascii")
        else:
            payload["value"] = value
        if ttl_seconds > 0:
            payload["ttl_seconds"] = int(ttl_seconds)
        self._request("PUT", f"/kv/{urllib.parse.quote(key, safe='')}", payload)

    def get(self, key: str, *, as_bytes: bool = False) -> str | bytes | None:
        if self._resp_host is not None:
            raw = self._resp_exec("GET", key)
            if raw is None:
                return None
            return raw if as_bytes else raw.decode("utf-8", errors="replace")

        q = "?encoding=base64" if as_bytes else ""
        status, data = self._request("GET", f"/kv/{urllib.parse.quote(key, safe='')}{q}", allow_404=True)
        if status == 404:
            return None
        return _decode_item_value(data, as_bytes=as_bytes)

    def delete(self, key: str) -> None:
        if self._resp_host is not None:
            self._resp_exec("DEL", key)
            return
        self._request("DELETE", f"/kv/{urllib.parse.quote(key, safe='')}")

    def batch(self, ops: Sequence[dict[str, Any]]) -> int:
        encoded_ops: list[dict[str, Any]] = []
        for op in ops:
            kind = op["op"].lower()
            entry: dict[str, Any] = {"op": kind, "key": op["key"]}
            if kind == "put":
                val = op.get("value", "")
                if isinstance(val, (bytes, bytearray, memoryview)):
                    entry["value_b64"] = base64.b64encode(bytes(val)).decode("ascii")
                else:
                    entry["value"] = val
                if op.get("ttl_seconds", 0) > 0:
                    entry["ttl_seconds"] = int(op["ttl_seconds"])
            encoded_ops.append(entry)
        _, data = self._request("POST", "/batch", {"ops": encoded_ops})
        return int(data.get("committed", 0))

    def scan(
        self,
        *,
        prefix: str = "",
        start: str = "",
        end: str = "",
        limit: int = 100,
        offset: int = 0,
        as_bytes: bool = False,
    ) -> list[tuple[str, str | bytes]]:
        params: dict[str, str] = {"limit": str(limit), "offset": str(offset)}
        if prefix:
            params["prefix"] = prefix
        if start:
            params["start"] = start
        if end:
            params["end"] = end
        if as_bytes:
            params["encoding"] = "base64"
        qs = urllib.parse.urlencode(params)
        _, data = self._request("GET", f"/scan?{qs}")
        out: list[tuple[str, str | bytes]] = []
        for item in data.get("items", []):
            out.append((item["key"], _decode_item_value(item, as_bytes=as_bytes)))
        return out

    # --- Vector Operations (packed float32 RESP2 fast path + HTTP fallback) ---

    def vadd(
        self,
        index: str,
        id: str,
        vector: Sequence[float],
        *,
        meta: dict[str, Any] | None = None,
        doc: str = "",
        ttl_seconds: int = 0,
        metric: str = "",
        index_type: str = "",
    ) -> int:
        item: dict[str, Any] = {"id": id, "vector": vector}
        if meta:
            item["meta"] = meta
        if doc:
            item["doc"] = doc
        if ttl_seconds > 0:
            item["ttl_seconds"] = int(ttl_seconds)
        return self.vadd_batch(index, [item], metric=metric, index_type=index_type)

    def vadd_batch(
        self,
        index: str,
        items: Sequence[dict[str, Any]],
        *,
        metric: str = "",
        index_type: str = "",
    ) -> int:
        if not items:
            return 0
        if self._resp_host is not None:
            return self._vadd_batch_resp(index, items, metric=metric, index_type=index_type)
        return self._vadd_batch_http(index, items, metric=metric, index_type=index_type)

    def _vadd_batch_resp(
        self,
        index: str,
        items: Sequence[dict[str, Any]],
        *,
        metric: str = "",
        index_type: str = "",
    ) -> int:
        total_added = 0
        cmds: list[list[str | bytes]] = []
        approx_bytes = 0

        for raw in items:
            packed = _pack_f32(raw["vector"])
            cmd: list[str | bytes] = ["VADD", index, raw["id"], packed]
            if metric:
                cmd.extend(("METRIC", metric))
            if index_type:
                cmd.extend(("TYPE", index_type))
            meta = raw.get("meta")
            if meta:
                cmd.extend(("META", json.dumps(meta, separators=(",", ":"))))
            doc = raw.get("doc")
            if doc:
                cmd.extend(("DOC", doc))
            ttl = raw.get("ttl_seconds", 0)
            if ttl > 0:
                cmd.extend(("EX", str(int(ttl))))

            est = 64 + len(packed) + len(doc or "") * 2
            if cmds and (len(cmds) >= _MAX_RESP_PIPELINE_ITEMS or approx_bytes + est > _MAX_RESP_PIPELINE_BYTES):
                self._resp_pipeline(cmds)
                total_added += len(cmds)
                cmds = []
                approx_bytes = 0
            cmds.append(cmd)
            approx_bytes += est

        if cmds:
            self._resp_pipeline(cmds)
            total_added += len(cmds)
        return total_added

    def _vadd_batch_http(
        self,
        index: str,
        items: Sequence[dict[str, Any]],
        *,
        metric: str = "",
        index_type: str = "",
    ) -> int:
        total_added = 0
        chunk: list[dict[str, Any]] = []
        approx_bytes = 0
        path = f"/vectors/{urllib.parse.quote(index, safe='')}/add"

        def _flush() -> None:
            nonlocal total_added, chunk, approx_bytes
            if not chunk:
                return
            payload: dict[str, Any] = {"items": chunk}
            if metric:
                payload["metric"] = metric
            if index_type:
                payload["type"] = index_type
            _, data = self._request("POST", path, payload)
            total_added += int(data.get("added", len(chunk)))
            chunk = []
            approx_bytes = 0

        for raw in items:
            norm = {
                "id": raw["id"],
                "vector": _to_float_list(raw["vector"]),
            }
            if raw.get("meta"):
                norm["meta"] = raw["meta"]
            if raw.get("doc"):
                norm["doc"] = raw["doc"]
            if raw.get("ttl_seconds", 0) > 0:
                norm["ttl_seconds"] = int(raw["ttl_seconds"])
            est = 64 + len(norm["vector"]) * 12 + len(norm.get("doc", "")) * 2
            if chunk and (approx_bytes + est > _MAX_HTTP_BATCH_BYTES or len(chunk) >= 512):
                _flush()
            chunk.append(norm)
            approx_bytes += est

        _flush()
        return total_added

    def vsearch(
        self,
        index: str,
        vector: Sequence[float],
        *,
        top_k: int = 10,
        filter: dict[str, Any] | None = None,
        include_doc: bool = True,
        include_meta: bool = True,
    ) -> list[VectorHit]:
        if self._resp_host is not None:
            cmd: list[str | bytes] = ["VSEARCH", index, _pack_f32(vector), "TOP", str(int(top_k))]
            if filter:
                cmd.extend(("FILTER", json.dumps(filter, separators=(",", ":"))))
            if include_meta:
                cmd.append("WITHMETA")
            if include_doc:
                cmd.append("WITHDOC")
            rows = self._resp_exec(*cmd)
            hits: list[VectorHit] = []
            for row in rows or ():
                pos = 2
                meta: dict[str, Any] = {}
                doc = ""
                if include_meta:
                    raw_meta = row[pos]
                    if raw_meta:
                        meta = json.loads(raw_meta.decode("utf-8"))
                    pos += 1
                if include_doc:
                    raw_doc = row[pos]
                    if raw_doc:
                        doc = raw_doc.decode("utf-8", errors="replace")
                hits.append(
                    VectorHit(
                        id=row[0].decode("utf-8"),
                        score=float(row[1]),
                        meta=meta,
                        doc=doc,
                    )
                )
            return hits

        payload: dict[str, Any] = {
            "vector": _to_float_list(vector),
            "top_k": int(top_k),
            "include_doc": bool(include_doc),
            "include_meta": bool(include_meta),
        }
        if filter:
            payload["filter"] = filter
        path = f"/vectors/{urllib.parse.quote(index, safe='')}/search"
        _, data = self._request("POST", path, payload)
        hits = []
        for row in data.get("results") or []:
            hits.append(
                VectorHit(
                    id=row["id"],
                    score=float(row["score"]),
                    meta=row.get("meta") or {},
                    doc=row.get("doc") or "",
                )
            )
        return hits

    def vdel(self, index: str, id: str) -> bool:
        if self._resp_host is not None:
            return bool(self._resp_exec("VDEL", index, id))
        idx_q = urllib.parse.quote(index, safe="")
        id_q = urllib.parse.quote(id, safe="")
        _, data = self._request("DELETE", f"/vectors/{idx_q}/{id_q}")
        return bool(data.get("deleted", False))

    def vinfo(self, index: str | None = None) -> dict[str, Any] | list[dict[str, Any]] | None:
        if index is None:
            _, data = self._request("GET", "/vectors")
            return data.get("indexes", [])
        status, data = self._request("GET", f"/vectors/{urllib.parse.quote(index, safe='')}", allow_404=True)
        if status == 404:
            return None
        return data


VernKV = Vern


def _pack_f32(vec: Any) -> bytes:
    if sys.byteorder == "little":
        dtype = getattr(vec, "dtype", None)
        if getattr(dtype, "str", None) == "<f4" and getattr(vec, "ndim", 0) == 1:
            flags = getattr(vec, "flags", None)
            if flags is not None and flags["C_CONTIGUOUS"]:
                return vec.tobytes()
    n = len(vec)
    if n == 0:
        raise VernError("vector must not be empty")
    return struct.pack(f"<{n}f", *vec)


def _to_float_list(vec: Any) -> list[float]:
    if hasattr(vec, "tolist"):
        return [float(x) for x in vec.tolist()]
    return [float(x) for x in vec]


def _encode_resp_cmd(parts: Sequence[str | bytes]) -> bytes:
    out = [f"*{len(parts)}\r\n".encode("ascii")]
    for part in parts:
        b = bytes(part) if isinstance(part, (bytes, bytearray, memoryview)) else str(part).encode("utf-8")
        out.append(f"${len(b)}\r\n".encode("ascii"))
        out.append(b)
        out.append(b"\r\n")
    return b"".join(out)


def _read_exact(rfile: Any, n: int) -> bytes:
    buf = rfile.read(n)
    if buf is None or len(buf) != n:
        raise EOFError("unexpected EOF from Vern RESP2 connection")
    return buf


def _read_resp_reply(rfile: Any) -> Any:
    line = rfile.readline()
    if not line or not line.endswith(b"\r\n"):
        raise EOFError("unexpected EOF reading RESP2 header")
    prefix = line[:1]
    body = line[1:-2]
    if prefix == b"+":
        return body.decode("utf-8", errors="replace")
    if prefix == b"-":
        msg = body.decode("utf-8", errors="replace")
        clean = msg[4:] if msg.startswith("ERR ") else msg
        status = 404 if "not found" in clean.lower() else None
        raise _RESPServerError(clean, status_code=status)
    if prefix == b":":
        return int(body)
    if prefix == b"$":
        size = int(body)
        if size < 0:
            return None
        data = _read_exact(rfile, size)
        if _read_exact(rfile, 2) != b"\r\n":
            raise VernError("malformed RESP2 bulk trailer")
        return data
    if prefix == b"*":
        count = int(body)
        if count < 0:
            return None
        return [_read_resp_reply(rfile) for _ in range(count)]
    raise VernError(f"unsupported RESP2 prefix: {prefix!r}")


def _decode_item_value(item: dict[str, Any], *, as_bytes: bool) -> str | bytes:
    if "value_b64" in item and item["value_b64"] is not None:
        raw = base64.b64decode(item["value_b64"])
        return raw if as_bytes else raw.decode("utf-8", errors="replace")
    val = item.get("value", "")
    return val.encode("utf-8") if as_bytes else val


def _drain_stream(stream: Any) -> None:
    try:
        for _ in stream:
            pass
    except Exception:
        pass


def _terminate_proc(proc: subprocess.Popen[str]) -> None:
    try:
        if proc.poll() is None:
            try:
                sig = signal.SIGTERM if os.name == "nt" else signal.SIGINT
                proc.send_signal(sig)
                proc.wait(timeout=5)
            except Exception:
                try:
                    proc.terminate()
                    proc.wait(timeout=2)
                except Exception:
                    proc.kill()
                    proc.wait(timeout=2)
    finally:
        for stream in (proc.stdout, proc.stderr, proc.stdin):
            if stream is not None:
                try:
                    stream.close()
                except Exception:
                    pass
