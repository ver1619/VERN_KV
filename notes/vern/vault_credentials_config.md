# Vault, Credentials & Live Configuration (`.config`)

Every VernKV database keeps its security, configuration, and session metadata inside a dedicated **`kv_vault/`** directory (`0700` permissions) right alongside the database files.

---

## 1. Where `kv_vault/` Lives (`GetVaultPath`)

- If your database directory does **not** end in `data` (e.g. `./my_db`), VernKV creates `./my_db/kv_vault/`.
- If your database directory ends in `data` (e.g. `./project/data`), VernKV places `kv_vault/` as a sibling directory (`./project/kv_vault/`) so configuration and credentials stay neatly separated from raw SSTables and WAL segments.

Inside `kv_vault/`:
- **`.config`** — Human-readable INI configuration file (`DefaultConfigFileContent`) created automatically on first `Open`.
- **`.credentials`** — AES-256-GCM encrypted JSON containing `username` and PBKDF2-hashed `password_hash` (`0600` permissions).
- **`.vault.key`** — Cryptographically random 32-byte encryption key (`0600` permissions) generated automatically if `VERNKV_MASTER_KEY` is not set.
- **`.vernkv_history`** — CLI command history saved per opened database (offline history is saved in `~/.vernkv/kv_vault/.vernkv_history`).

```mermaid
flowchart TD
    DBDir["Database Root (./my_db)"]
    Lock["LOCK (Exclusive OS Process Lock)"]
    Data["WAL Segments + MANIFEST + SSTables"]
    Vault["kv_vault/ (0700)"]
    Cfg[".config (INI Tuning)"]
    Creds[".credentials (AES-256-GCM Encrypted)"]
    Key[".vault.key (0600) or VERNKV_MASTER_KEY Env Var"]

    DBDir --> Lock
    DBDir --> Data
    DBDir --> Vault
    Vault --> Cfg
    Vault --> Creds
    Key -.->|"Encrypts / Decrypts"| Creds
```

---

## 2. Database Credentials & Authentication

VernKV enforces optional per-database authentication across **all** interfaces (`vernkv-cli`, `vernkv-server` HTTP Basic Auth, and `vernkv-server` RESP2 `AUTH`).

### Cryptographic Design
- **Password Hashing:** `pbkdf2-sha256` with **`100,000` iterations**, a random **16-byte salt**, and constant-time comparison (`subtle.ConstantTimeCompare`).
- **Vault Encryption:** `.credentials` JSON is sealed with **AES-256-GCM** using either:
  1. `VERNKV_MASTER_KEY` environment variable (`sha256(VERNKV_MASTER_KEY)`), or
  2. `<vaultDir>/.vault.key` (32 random bytes from `crypto/rand`, written with `0600` permissions).

> **Portability Tip:** If you enable credentials and move a database folder to another machine, either include `kv_vault/.vault.key` alongside the backup or export the same `VERNKV_MASTER_KEY` on both hosts.

### Setting & Changing Credentials (via `vernkv-cli`)
```text
OPEN ./my_db
SET user: admin
SET passwd: StrongPassword123!
CLOSE
```

Once credentials are set:
- **`OPEN ./my_db`** and **`DELETE DB ./my_db`** in `vernkv-cli` prompt for username (`Provide user_name:`) and masked password (`Provide password:`).
- **`EDIT .config`** prompts for password before allowing changes.
- **Changing existing username/password** requires entering the current password first.
- **`vernkv-server`** enforces HTTP Basic Auth on every route except `GET /health`, and requires `AUTH [username] <password>` (or `PING`) on RESP2 connections before running any KV/vector command (`NOAUTH Authentication required.`).

---

## 3. Exclusive Cross-Process Lock (`LOCK`)

Opening a database acquires `<dir>/LOCK`:
- **Linux / Unix:** `fcntl(F_SETLK)` write lock
- **Windows:** `LockFileEx` exclusive non-blocking lock

If `vernkv-server` already holds a database open, attempting to `OPEN` that same directory in `vernkv-cli` (or another `vernkv-server`) immediately returns `database is already locked by another process` (`ErrDBLocked`), preventing WAL or `MANIFEST` corruption.

---

## 4. Configuration File (`.config`) Reference

Configuration precedence order is:

**Programmatic `*engine.Config` > `<vaultDir>/.config` > System Defaults (`engine.DefaultConfig()`)**

### Complete `.config` Sections & Valid Values

```ini
[WAL]
Sync Mode = per-write fsync   # or: buffered (enabled/true/sync vs disabled/false/async)
WAL Directory = wal           # must be a single local subdirectory name (no '..' or '/')

[MEMTABLE]
Size Limit = 4 MB             # minimum: 64 KB (supports B, KB, MB, GB)

[STORAGE]
Block Size = 4 KB             # minimum: 512 B
Compression = None            # None | Zlib | Snappy | Zstd (or 0 | 1 | 2 | 3)

[COMPACTION]
L0 Trigger = 4                # positive integer (number of L0 files triggering compaction)
L1 Max Bytes = 64 MB          # minimum: 1 MB

[LIMITS]
Max Key Size = 64 KB          # positive byte size
Max Value Size = 8 MB         # positive byte size
```

> **Path Traversal Guard:** `ParseConfigFile` rejects non-local or nested `WAL Directory` values (such as `../evil` or `/tmp/wal`) so `.config` cannot redirect WAL writes outside the database root.

### Editing `.config` Interactively in `vernkv-cli`

```text
VIEW .config              # Preview current kv_vault/.config with line numbers
EDIT .config              # Enter interactive edit buffer (prompts for password if secured)
SET 5 Sync Mode = buffered
ADD Compression = Snappy
DEL 12
VIEW .config              # Preview buffered edits
SAVE .config              # Validates syntax & types, saves file, and hot-reloads db.ApplyConfig()
CANCEL .config            # Discards unsaved buffer edits
```
