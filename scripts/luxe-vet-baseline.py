#!/usr/bin/env python3
"""Strict differential go vet gate against the pinned, unmodified upstream."""
import collections
import pathlib
import re
import subprocess
import tempfile

BASE = "e220416fd477324be6d4e85491b1b2903a8bf4ee"
KNOWN = collections.Counter([
    "pkg/bits/reader.go:17:18: method ReadByte() byte should have signature ReadByte() (byte, error)",
    "pkg/bits/writer.go:14:18: method WriteByte(b byte) should have signature WriteByte(byte) error",
    "pkg/mqtt/message.go:22:19: method WriteByte(b byte) should have signature WriteByte(byte) error",
    *[f"pkg/webrtc/api.go:{line}:3: github.com/pion/webrtc/v4.RTCPFeedback struct literal uses unkeyed fields" for line in range(276, 280)],
    "pkg/webrtc/conn.go:230:2: unreachable code",
])

def run(args, cwd=None):
    subprocess.run(args, cwd=cwd, check=True)

def vet(cwd):
    result = subprocess.run(["go", "vet", "./..."], cwd=cwd, text=True,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    print(result.stdout, flush=True)
    diagnostics = collections.Counter()
    for line in result.stdout.splitlines():
        line = line.strip()
        if not line or line.startswith("# ") or line.startswith("go: downloading "):
            continue
        line = line.removeprefix("./")
        if not re.match(r"^[^:]+\.go:\d+:\d+: ", line):
            raise SystemExit(f"Unexpected vet output: {line}")
        diagnostics[line] += 1
    if result.returncode not in (0, 1) or (result.returncode != 0 and not diagnostics):
        raise SystemExit(f"Unexpected go vet exit code: {result.returncode}")
    if result.returncode == 0 and diagnostics:
        raise SystemExit("Unexpected successful vet with diagnostics")
    return diagnostics

root = pathlib.Path.cwd()
run(["git", "fetch", "--no-tags", "--depth=1", "origin", BASE])
with tempfile.TemporaryDirectory(prefix="luxe-vet-") as temp:
    baseline = pathlib.Path(temp) / "upstream"
    run(["git", "worktree", "add", "--detach", str(baseline), BASE])
    try:
        print("=== Original upstream v1.10.0 vet ===", flush=True)
        original = vet(baseline)
        if original != KNOWN:
            raise SystemExit(f"Upstream diagnostic set differs from reviewed baseline: {original - KNOWN}; missing: {KNOWN - original}")
        print("=== Candidate vet ===", flush=True)
        candidate = vet(root)
        for diagnostic in candidate:
            if diagnostic in original:
                path = diagnostic.split(":", 1)[0]
                if (root / path).read_bytes() != (baseline / path).read_bytes():
                    raise SystemExit(f"Existing diagnostic in a modified upstream file: {path}")
        new = candidate - original
        if new:
            raise SystemExit(f"New go vet diagnostics: {new}")
        print(f"PASS: no new vet diagnostics; {sum(candidate.values())} unchanged upstream diagnostics remain.", flush=True)
    finally:
        run(["git", "worktree", "remove", "--force", str(baseline)])
