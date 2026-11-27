"""Binary discovery for bundled or source-built vernkv-server."""

from __future__ import annotations

import importlib.resources
import os
import platform
import shutil
import subprocess
import sys
from pathlib import Path


def _exe_name() -> str:
    return "vernkv-server.exe" if platform.system().lower() == "windows" else "vernkv-server"


def _bundled_binary() -> Path | None:
    try:
        bin_dir = importlib.resources.files("vernkv").joinpath("_bin")
        candidate = Path(str(bin_dir)) / _exe_name()
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return candidate
    except Exception:
        return None
    return None


def _find_repo_root() -> Path | None:
    starts = [Path(__file__).resolve().parent, Path.cwd().resolve()]
    for start in starts:
        for parent in (start, *start.parents):
            if (parent / "go.mod").is_file() and (parent / "cmd" / "vernkv-server" / "main.go").is_file():
                return parent
    return None


def _build_from_repo(repo_root: Path) -> Path | None:
    go_bin = shutil.which("go")
    if not go_bin:
        return None
    cache_dir = Path(os.environ.get("XDG_CACHE_HOME", Path.home() / ".cache")) / "vernkv" / "bin"
    cache_dir.mkdir(parents=True, exist_ok=True)
    target = cache_dir / _exe_name()
    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    res = subprocess.run(
        [go_bin, "build", "-o", str(target), "./cmd/vernkv-server"],
        cwd=str(repo_root),
        env=env,
        capture_output=True,
        text=True,
    )
    if res.returncode != 0:
        raise RuntimeError(f"failed to build vernkv-server from source:\n{res.stderr}")
    return target


def resolve_server_binary(explicit: str | os.PathLike[str] | None = None) -> Path:
    """Locate vernkv-server from explicit path, env, bundled wheel binary, PATH, or Go source."""
    if explicit is not None:
        p = Path(explicit).expanduser().resolve()
        if p.is_file():
            return p
        raise FileNotFoundError(f"vernkv-server binary not found at {p}")

    if env_bin := os.environ.get("VERNKV_SERVER_BIN"):
        p = Path(env_bin).expanduser().resolve()
        if p.is_file():
            return p
        raise FileNotFoundError(f"VERNKV_SERVER_BIN points to missing file: {p}")

    if bundled := _bundled_binary():
        return bundled

    if on_path := shutil.which(_exe_name()):
        return Path(on_path)

    if repo_root := _find_repo_root():
        if built := _build_from_repo(repo_root):
            return built

    raise FileNotFoundError(
        "Could not locate vernkv-server binary. Install a platform wheel, set VERNKV_SERVER_BIN, "
        "add vernkv-server to PATH, or ensure Go is installed when running inside the vernkv repo."
    )


def run_server_cli() -> None:
    """Console script entrypoint forwarding CLI flags to vernkv-server."""
    binary = resolve_server_binary()
    os.execv(str(binary), [str(binary), *sys.argv[1:]])
