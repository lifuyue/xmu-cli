#!/usr/bin/env python3
"""Build deterministic xmucli archives with only the CLI and public docs."""

import argparse
import gzip
import hashlib
import io
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
DOCS = (
    "README.md", "docs/design.md", "docs/verification.md",
    "skills/xmucli/SKILL.md", "web/README.md", "internal/signweb/public/NOTICE.txt",
    "deploy/README.md", "deploy/tunnel.md", "deploy/xmucli-tunnel.service",
    "docs/verification-v0.2.md", "docs/phone-dashboard.png", "docs/phone-guest.png",
    "docs/phone-results.png", "docs/phone-invite.png", "docs/phone-waiting.png",
    "docs/phone-number.png", "docs/phone-radar.png", "docs/phone-scanner.png",
)
TARGETS = [(system, arch) for system in ("darwin", "linux", "windows")
           for arch in ("arm64", "amd64")]


def go(*args, env=None):
    return subprocess.check_output(["go", *args], cwd=ROOT, text=True, env=env).strip()


def notices(env):
    modules = go("list", "-deps", "-mod=readonly", "-f",
                 "{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}",
                 "./cmd/xmucli", env=env)
    scanner = (ROOT / "internal/signweb/public/NOTICE.txt").read_text(encoding="utf-8").strip()
    sections = {scanner: ["jsQR 1.4.0 (embedded scanner)"]}
    runtime = Path(go("env", "GOROOT")) / "LICENSE"
    sections[runtime.read_text(encoding="utf-8").strip()] = [go("env", "GOVERSION")]
    for row in sorted(set(modules.splitlines())):
        if not row:
            continue
        name, version, directory = row.split("|", 2)
        files = [p for p in Path(directory).iterdir()
                 if p.is_file() and p.name.split(".")[0].upper() in ("LICENSE", "LICENCE", "NOTICE")]
        if not files:
            raise ValueError("Missing license for " + name)
        for path in sorted(files):
            text = path.read_text(encoding="utf-8").strip()
            sections.setdefault(text, []).append(name + " " + version)
    return "".join("=" * 72 + "\n" + "\n".join(titles) + "\n\n" + text + "\n\n"
                   for text, titles in sections.items()).encode("utf-8")


def archive(path, entries):
    if path.suffix == ".zip":
        with zipfile.ZipFile(path, "x") as target:
            for name, mode, data in entries:
                info = zipfile.ZipInfo(name)
                info.create_system = 3
                info.external_attr = (0o100000 | mode) << 16
                target.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    else:
        with path.open("xb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as gz:
            with tarfile.open(mode="w", fileobj=gz, format=tarfile.USTAR_FORMAT) as target:
                for name, mode, data in entries:
                    info = tarfile.TarInfo(name)
                    info.mode = mode
                    info.size = len(data)
                    target.addfile(info, io.BytesIO(data))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, default=ROOT / "dist")
    args = parser.parse_args()
    dest = args.out.resolve()
    dest.mkdir(parents=True, exist_ok=True)
    if any(dest.iterdir()):
        parser.error("Choose an empty output directory")
    text = (ROOT / "internal/cli/app.go").read_text(encoding="utf-8")
    version = re.search(r'^var Version = "(\d+\.\d+\.\d+)"$', text, re.M).group(1)
    docs = [(name, 0o644, (ROOT / name).read_bytes()) for name in DOCS]
    checksums = []
    with tempfile.TemporaryDirectory(dir=dest) as tmp:
        for system, arch in TARGETS:
            print(f"Building xmucli {version} {system}/{arch}", flush=True)
            env = dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch, GOWORK="off")
            exe = "xmucli.exe" if system == "windows" else "xmucli"
            binary = Path(tmp) / exe
            go("build", "-buildvcs=false", "-mod=readonly", "-trimpath",
               "-ldflags=-s -w", "-o", str(binary), "./cmd/xmucli", env=env)
            files = [(exe, 0o755, binary.read_bytes()), *docs,
                     ("THIRD_PARTY_NOTICES.txt", 0o644, notices(env))]
            if system == "linux":
                install = [(name, 0o644 if name.endswith(".service") else 0o755,
                            (ROOT / "deploy" / name).read_bytes())
                           for name in ("install.sh", "xmucli.service", "xmucli-admin")]
                sums = "".join(f"{hashlib.sha256(data).hexdigest()}  {filename}\n"
                               for filename, _, data in [files[0], *install])
                files.extend([*install, ("server.sha256", 0o644, sums.encode("ascii"))])
            suffix = "zip" if system == "windows" else "tar.gz"
            name = f"xmucli_{version}_{system}_{arch}.{suffix}"
            archive(dest / name, files)
            digest = hashlib.sha256((dest / name).read_bytes()).hexdigest()
            checksums.append(f"{digest}  {name}\n")
    (dest / "SHA256SUMS").write_text("".join(sorted(checksums)), encoding="ascii")


if __name__ == "__main__":
    main()
