# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check the actual runtime base and APT tar when either pin changes."""

import json
import sys
import tarfile
from email.parser import Parser
from pathlib import Path


def main(base, overlay, lock):
    def blob(descriptor):
        algorithm, digest = descriptor["digest"].split(":")
        return base / "blobs" / algorithm / digest

    index = json.loads((base / "index.json").read_bytes())
    manifest = json.loads(blob(index["manifests"][0]).read_bytes())
    arch = json.loads(blob(manifest["config"]).read_bytes())["architecture"]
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
        payload = {m.name.removeprefix("./") for m in archive if not m.isdir()}
    conflicts = sorted(payload & paths)
    if conflicts:
        sys.exit(f"{arch} utility layer overwrites base files: {conflicts[:10]}")

    for tool in ("bin/curl", "bin/ipmitool", "sbin/ibstat", "bin/jq", "bin/tesseract", "bin/corelist"):
        if f"usr/{tool}" not in payload:
            sys.exit(f"{arch} utility layer is missing /usr/{tool}")
    for library in ("libgomp.so.1", "libperl.so.5.38"):
        if not any(path.endswith("/" + library) for path in payload):
            sys.exit(f"{arch} utility layer is missing {library}")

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
    main(*map(Path, sys.argv[1:]))
