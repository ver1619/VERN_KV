#!/usr/bin/env python3
"""Build PEP 427 platform wheels bundling CGO_ENABLED=0 vernkv-server binaries."""

from __future__ import annotations

import argparse
import base64
import hashlib
import os
import platform
import shutil
import stat
import subprocess
import tempfile
import tomllib
import zipfile
from pathlib import Path

TARGETS: dict[str, tuple[str, str, str]] = {
    "linux-amd64": ("linux", "amd64", "manylinux_2_17_x86_64.manylinux2014_x86_64"),
    "linux-arm64": ("linux", "arm64", "manylinux_2_17_aarch64.manylinux2014_aarch64"),
    "windows-amd64": ("windows", "amd64", "win_amd64"),
}


def detect_host_target() -> str:
    sys_name = platform.system().lower()
    mach = platform.machine().lower()
    arch = "arm64" if mach in ("arm64", "aarch64") else "amd64"
    key = f"{sys_name}-{arch}"
    if key not in TARGETS:
        raise RuntimeError(f"unsupported host target: {key}")
    return key


def _hash_digest(data: bytes) -> str:
    digest = hashlib.sha256(data).digest()
    return "sha256=" + base64.urlsafe_b64encode(digest).rstrip(b"=").decode("ascii")


def _build_metadata(pyproject: dict, version: str, readme: str) -> str:
    proj = pyproject["project"]
    lines = [
        "Metadata-Version: 2.1",
        f"Name: {proj['name']}",
        f"Version: {version}",
        f"Summary: {proj['description']}",
        "License: Apache-2.0",
        f"Requires-Python: {proj['requires-python']}",
    ]
    for dep in proj.get("dependencies", []):
        lines.append(f"Requires-Dist: {dep}")
    for label, url in proj.get("urls", {}).items():
        lines.append(f"Project-URL: {label}, {url}")
    if proj.get("keywords"):
        lines.append(f"Keywords: {','.join(proj['keywords'])}")
    for clf in proj.get("classifiers", []):
        lines.append(f"Classifier: {clf}")

    opt_deps: dict[str, list[str]] = proj.get("optional-dependencies", {})
    for extra_name in opt_deps:
        lines.append(f"Provides-Extra: {extra_name}")
    for extra_name, deps in opt_deps.items():
        for dep in deps:
            lines.append(f'Requires-Dist: {dep}; extra == "{extra_name}"')

    lines.append("Description-Content-Type: text/markdown")
    lines.append("")
    lines.append(readme)
    return "\n".join(lines)


def _build_entry_points(pyproject: dict) -> str:
    scripts: dict[str, str] = pyproject.get("project", {}).get("scripts", {})
    lines = ["[console_scripts]"]
    for name, target in scripts.items():
        lines.append(f"{name} = {target}")
    lines.append("")
    return "\n".join(lines)


def build_wheel(repo_root: Path, out_dir: Path, target_name: str, version_override: str | None) -> Path:
    pyproject_path = repo_root / "sdk" / "python" / "pyproject.toml"
    pyproject = tomllib.loads(pyproject_path.read_text(encoding="utf-8"))
    pkg_name = pyproject["project"]["name"]
    version = version_override or pyproject["project"]["version"]

    goos, goarch, plat_tag = TARGETS[target_name]
    exe_name = "vernkv-server.exe" if goos == "windows" else "vernkv-server"
    dist_info = f"{pkg_name}-{version}.dist-info"
    wheel_name = f"{pkg_name}-{version}-py3-none-{plat_tag}.whl"
    wheel_path = out_dir / wheel_name

    with tempfile.TemporaryDirectory() as tmp:
        bin_path = Path(tmp) / exe_name
        env = os.environ.copy()
        env["CGO_ENABLED"] = "0"
        env["GOOS"] = goos
        env["GOARCH"] = goarch
        res = subprocess.run(
            ["go", "build", "-ldflags=-s -w", "-o", str(bin_path), "./cmd/vernkv-server"],
            cwd=str(repo_root),
            env=env,
            capture_output=True,
            text=True,
        )
        if res.returncode != 0:
            raise RuntimeError(f"go build failed for {target_name}:\n{res.stderr}")

        sdk_src = repo_root / "sdk" / "python" / "src" / pkg_name
        readme_path = repo_root / "sdk" / "python" / "README.md"
        if not readme_path.is_file():
            readme_path = repo_root / "README.md"
        readme = readme_path.read_text(encoding="utf-8") if readme_path.is_file() else ""

        records: list[tuple[str, str, int]] = []
        with zipfile.ZipFile(wheel_path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
            def _write_bytes(arcname: str, data: bytes, executable: bool = False) -> None:
                zi = zipfile.ZipInfo(arcname)
                mode = 0o755 if executable else 0o644
                zi.external_attr = (stat.S_IFREG | mode) << 16
                zf.writestr(zi, data)
                records.append((arcname, _hash_digest(data), len(data)))

            for py_file in sorted(sdk_src.glob("*.py")):
                _write_bytes(f"{pkg_name}/{py_file.name}", py_file.read_bytes())

            _write_bytes(f"{pkg_name}/_bin/{exe_name}", bin_path.read_bytes(), executable=True)
            _write_bytes(f"{dist_info}/entry_points.txt", _build_entry_points(pyproject).encode("utf-8"))

            wheel_meta = (
                "Wheel-Version: 1.0\n"
                "Generator: vern-build-wheels\n"
                "Root-Is-Purelib: false\n"
                f"Tag: py3-none-{plat_tag}\n"
            )
            _write_bytes(f"{dist_info}/WHEEL", wheel_meta.encode("utf-8"))
            _write_bytes(f"{dist_info}/METADATA", _build_metadata(pyproject, version, readme).encode("utf-8"))

            rec_lines = [f"{name},{digest},{size}" for name, digest, size in records]
            rec_lines.append(f"{dist_info}/RECORD,,")
            rec_bytes = ("\n".join(rec_lines) + "\n").encode("utf-8")
            zi = zipfile.ZipInfo(f"{dist_info}/RECORD")
            zi.external_attr = (stat.S_IFREG | 0o644) << 16
            zf.writestr(zi, rec_bytes)

    return wheel_path


def main() -> None:
    parser = argparse.ArgumentParser(description="Build Vern platform Python wheels")
    parser.add_argument("--target", default="host", help="Target name, 'host', or 'all'")
    parser.add_argument("--out", default="dist", help="Output directory for wheels")
    parser.add_argument("--version", default=None, help="Override version from pyproject.toml")
    args = parser.parse_args()

    if not shutil.which("go"):
        raise SystemExit("go compiler not found in PATH")

    repo_root = Path(__file__).resolve().parents[3]
    out_dir = Path(args.out).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)

    if args.target == "all":
        targets = list(TARGETS.keys())
    elif args.target == "host":
        targets = [detect_host_target()]
    else:
        targets = [args.target]

    for t in targets:
        if t not in TARGETS:
            raise SystemExit(f"unknown target {t!r}; expected one of {', '.join(TARGETS)}")
        whl = build_wheel(repo_root, out_dir, t, args.version)
        print(f"Built {whl}")


if __name__ == "__main__":
    main()
