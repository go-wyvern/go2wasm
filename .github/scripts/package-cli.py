"""Build one CLI archive from a clean release tag. Run in the tagged checkout."""

import gzip
import io
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def notices():
    root = Path(output("go", "env", "GOROOT"))
    parts = ["Go", (root / "LICENSE").read_bytes(), "Portable Go and math sources",
             Path("internal/stdlib/LICENSE.go.txt").read_bytes(),
             Path("internal/stdlib/LICENSE.math.txt").read_bytes()]
    fmt = "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}"
    deps = output("go", "list", "-mod=readonly", "-deps", "-f", fmt, "./cmd/go2wasm")
    for dep in sorted(set(deps.splitlines())):
        if not dep:
            continue
        name, directory = dep.split("\t")
        parts.extend([name, (Path(directory) / "LICENSE").read_bytes()])
        for filename in ("NOTICE", "PATENTS"):
            extra = Path(directory) / filename
            if extra.is_file():
                parts.append(extra.read_bytes())
    return b"\n".join(p.encode() if isinstance(p, str) else p for p in parts)


def package(tag, target, destination):
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?", tag):
        raise SystemExit("Expected a version tag such as v0.8.0")
    commit = output("git", "rev-parse", "--verify", f"refs/tags/{tag}^{{commit}}")
    if output("git", "rev-parse", "HEAD") != commit or output("git", "status", "--porcelain"):
        raise SystemExit(f"Expected a clean checkout of {tag}")
    goos, arch = target.split("/")
    os.environ.update(CGO_ENABLED="0", GOOS=goos, GOARCH=arch, GOWORK="off")
    stem = f"go2wasm_{tag}_{goos}_{arch}"
    exe = "go2wasm.exe" if goos == "windows" else "go2wasm"
    print(f"Building {stem} from {commit} with {output('go', 'version')}", flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        cli = Path(tmp) / exe
        subprocess.run(["go", "build", "-trimpath", "-mod=readonly", "-buildvcs=true",
                        "-ldflags=-s -w", "-o", cli, "./cmd/go2wasm"], check=True)
        info = output("go", "version", "-m", cli)
        for setting in (f"GOOS={goos}", f"GOARCH={arch}", f"vcs.revision={commit}", "vcs.modified=false"):
            if setting not in info.split():
                raise SystemExit(f"Missing {setting} in {info}")
        if output("go", "env", "GOHOSTOS", "GOHOSTARCH").splitlines() == [goos, arch]:
            if output(cli, "run", "-func", "SumSquares", "./examples/standalone", "10") != "385":
                raise SystemExit("SumSquares(10) failed")
            print("SumSquares(10) = 385")
        files = {exe: cli.read_bytes(), "NOTICE.txt": notices()}
    for doc in ("README.md", "README_ZH.md"):
        files[doc] = Path(doc).read_bytes()

    # Fixed timestamps and permissions keep archive metadata independent of the runner.
    timestamp = int(output("git", "show", "-s", "--format=%ct", "HEAD"))
    destination.mkdir(parents=True, exist_ok=True)
    if goos == "windows":
        with zipfile.ZipFile(destination / (stem + ".zip"), "w") as archive:
            for name, data in files.items():
                entry = zipfile.ZipInfo(f"{stem}/{name}", time.gmtime(timestamp)[:6])
                archive.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED)
    else:
        with (destination / (stem + ".tar.gz")).open("wb") as raw:
            with gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=timestamp) as gz:
                with tarfile.open(fileobj=gz, mode="w") as archive:
                    for name, data in files.items():
                        entry = tarfile.TarInfo(f"{stem}/{name}")
                        entry.size = len(data)
                        entry.mode = 0o755 if name == exe else 0o644
                        entry.mtime = timestamp
                        archive.addfile(entry, io.BytesIO(data))


if __name__ == "__main__":
    package(sys.argv[1], sys.argv[2], Path(sys.argv[3]))
