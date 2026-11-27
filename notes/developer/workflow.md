# Developer Workflow, Build Automation & Releases

Guide for contributors building, testing, and releasing **VernKV (`github.com/ver1619/VERN_KV`)** locally and through GitHub Actions.

---

## 1. Local Prerequisites

- **Go `1.25+`** (`CGO_ENABLED=0` compatible; the only external direct Go module dependency is `github.com/chzyer/readline` for the interactive CLI)
- **Python `3.9+`** (`venv`/`pip` or **`uv`**) for building and testing the zero-dependency `vernkv` Python package
- **`make`** on Linux (Windows contributors should use **Git Bash** from [Git for Windows](https://gitforwindows.org/) for Bash scripts, or invoke `go` and `python` directly in PowerShell/Git Bash)

---

## 2. Repository Map

| Path | Responsibility |
|---|---|
| `engine/` | Core LSM database, WAL group commit, snapshots, TTL, compaction, `LOCK`, configuration parser, and `kv_vault` credentials |
| `memtable/`, `wal/`, `sstable/`, `manifest/` | Low-level LSM write buffer, CRC32 log segments, sorted SSTables, and atomic manifest journal |
| `internal/`, `iter/`, `iterators/`, `query/` | Internal keys, LRU block cache, lazy stream combinators, multi-way merge iterators, and `DBStats` |
| `vector/` | Pure-Go `FlatIndex`, `HNSWIndex`, metadata filtering, and LSM-backed `Store` |
| `server/` | Dual-protocol network server exposing Redis RESP2 TCP and HTTP JSON REST endpoints |
| `cmd/vernkv-cli/`, `cmd/vernkv-server/` | Interactive REPL CLI and standalone dual-protocol network server entrypoints |
| `sdk/python/` | `vernkv` Python SDK, automated integration tests, and PEP 427 Linux/Windows wheel packager |
| `tests/` | Integration, deterministic replay, and crash-recovery test suites |
| `notes/` | Architecture, developer, end-user, and sandbox/workspace walkthroughs (`notes/dev-test/`) |
| `.github/workflows/` | Automated CI (`ci`) on Linux/Windows and automated GitHub Release + PyPI publishing (`release`) |

---

## 3. Daily `Makefile` Commands

```bash
make help        # List available automation targets
make build       # Build static binaries into ./bin/ (vernkv-server, vernkv-cli)
make test        # Run go vet, full Go tests, and strict Python SDK tests
make wheel       # Build host OS Python wheel into ./dist/
make wheels      # Cross-compile Linux (amd64/arm64) & Windows (amd64) wheels
make release     # Cross-compile all Linux & Windows binaries + wheels into ./dist/
make clean       # Remove ./bin/ and ./dist/
```

---

## 4. Clean Testing Hygiene

- Keep database files out of the repository root by running manual tests inside a separate folder (`$HOME/vern_sandbox` or a standalone `~/vern_ai_workspace`) as shown in [notes/dev-test/vern.md](../dev-test/vern.md) and [notes/dev-test/vern_ai.md](../dev-test/vern_ai.md).
- Every Go test should use `t.TempDir()` or `b.TempDir()`.
- Never commit `kv_vault/`, `.vault.key`, `.credentials`, `LOCK`, `MANIFEST`, `*.sst`, `*.wal`, `bin/`, `dist/`, `.venv/`, or `*:Zone.Identifier` metadata files (all ignored in `.gitignore`).

---

## 5. CI/CD & Release Pipeline

```mermaid
flowchart LR
    Push["Push / PR to main"] --> CI["Linux & Windows CI Workflow"]
    CI --> Test["Run Go + Python SDK Tests (-W error)"]

    Tag["Push Version Tag (v1.0.0.post1)"] --> Rel["Release Workflow"]
    Rel --> Verify["Verify Full Test Suite"]
    Verify --> Cross["Cross-Compile Linux & Windows Artifacts"]
    Cross --> GH["Upload Binaries & Wheels to GitHub Release"]
    Cross --> Stage["Stage .whl Files"]
    Stage --> PyPI["Publish to PyPI via Trusted Publishing"]
```

- **Supported Release Platforms:** **Linux** (`linux-amd64`, `linux-arm64`) and **Windows** (`windows-amd64`).
- **PyPI Publishing:** Uses PyPI **Trusted Publishing** (`id-token: write`, project `vernkv`, owner `ver1619`, repository `VERN_KV`, workflow `release.yml`, blank environment).
