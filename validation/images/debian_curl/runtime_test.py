# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check the actual runtime base and APT tar when either pin changes."""

import json
import sys
import tarfile
from email.parser import Parser
from pathlib import Path


def main(arch, base, overlay, lock):
    def blob(descriptor):
        algorithm, digest = descriptor["digest"].split(":")
        return base / "blobs" / algorithm / digest

    index = json.loads((base / "index.json").read_bytes())
    manifest = json.loads(blob(index["manifests"][0]).read_bytes())
    base_arch = json.loads(blob(manifest["config"]).read_bytes())["architecture"]
    if base_arch != arch:
        sys.exit(f"expected {arch} base, got {base_arch}")

    paths = set()
    status = ""
    for layer in manifest["layers"]:
        with tarfile.open(blob(layer)) as archive:
            for member in archive:
                name = member.name.removeprefix("./")
                if not member.isdir():
                    paths.add(name)
                if name == "var/lib/dpkg/status":
                    status = archive.extractfile(member).read().decode()

    with tarfile.open(overlay) as archive:
        payload = {m.name.removeprefix("./"): m for m in archive if not m.isdir()}
        conflicts = sorted(payload.keys() & paths)
        if conflicts:
            sys.exit(f"{arch} utility layer overwrites base files: {conflicts[:10]}")

        # Both platforms use little-endian ELF64. Check e_machine without running the binaries.
        machine = {"amd64": 62, "arm64": 183}[arch]
        for tool in ("bin/curl", "bin/ipmitool", "sbin/ibstat", "bin/jq", "bin/tesseract"):
            member = payload.get(f"usr/{tool}")
            if not member:
                sys.exit(f"{arch} utility layer is missing /usr/{tool}")
            with archive.extractfile(member) as binary:
                header = binary.read(20)
            if not header.startswith(b"\x7fELF\x02\x01") or int.from_bytes(header[18:20], "little") != machine:
                sys.exit(f"expected {arch} ELF executable at /usr/{tool}")

    if "usr/bin/corelist" not in payload:
        sys.exit(f"{arch} utility layer is missing /usr/bin/corelist")
    triplet = {"amd64": "x86_64-linux-gnu", "arm64": "aarch64-linux-gnu"}[arch]
    for library in ("libgomp.so.1", "libperl.so.5.38"):
        if f"usr/lib/{triplet}/{library}" not in payload:
            sys.exit(f"{arch} utility layer is missing /usr/lib/{triplet}/{library}")

    packages = [Parser().parsestr(record) for record in status.strip().split("\n\n")]
    installed = {p["Package"]: p["Version"] for p in packages}
    matched = {p["name"]: p["version"] for p in json.loads(lock.read_bytes())["packages"] if p["arch"] == arch}
    for name, required in (
        ("libgomp1", "gcc-14-base"),
        ("perl", "perl-base"),
        ("libperl5.38t64", "perl-base"),
        ("perl-modules-5.38", "perl-base"),
    ):
        if matched[name] != installed[required]:
            sys.exit(f"{arch} {name} {matched[name]} does not match {required} {installed[required]}")


if __name__ == "__main__":
    main(sys.argv[1], *map(Path, sys.argv[2:]))
