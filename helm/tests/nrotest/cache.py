# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Populate an isolated Helm cache with locked upstream charts for offline tests.

Helmfile validation uses these helpers to seed repository indexes from the
provided archive cache and verify archive checksums against the upstream lock.
"""

import hashlib
import json
import shutil
import tarfile
from pathlib import Path

from nrotest.helpers import check, mkdir, write_text


def seed_helm_cache(lock, charts, env):
    """Serve the lock's archives to Helm from the content cache and an index of only the pinned versions."""
    check.true(
        charts and (Path(charts) / "content").is_dir(),
        "NRO_UPSTREAM_CHARTS must contain the pinned content cache; use Bazel",
    )
    cache, config = Path(env["HELM_CACHE_HOME"]), Path(env["HELM_CONFIG_HOME"])
    mkdir(cache / "repository")
    mkdir(config)
    shutil.copytree(Path(charts) / "content", cache / "content", dirs_exist_ok=True)
    repositories, entries = {}, {}
    for chart in lock["charts"]:
        repo, name = chart["chart"].split("/", 1)
        repositories[repo] = {"name": repo, "url": chart["repository"]}
        entries.setdefault(repo, {})[name] = [
            {
                "apiVersion": "v2",
                "name": name,
                "version": chart["version"],
                "digest": chart["sha256"],
                "urls": [chart["url"]],
            }
        ]
    # JSON is YAML 1.2 and avoids a separate YAML parser's scalar conversion rules.
    write_text(
        config / "repositories.yaml",
        json.dumps(
            {
                "apiVersion": "",
                "generated": "0001-01-01T00:00:00Z",
                "repositories": [repositories[r] for r in sorted(repositories)],
            }
        ),
    )
    for repo in sorted(entries):
        write_text(
            cache / "repository" / f"{repo}-index.yaml", json.dumps({"apiVersion": "v1", "entries": entries[repo]})
        )


def verify_lock(lock, cache):
    """Check that every pinned chart is in the cache with its locked sha256."""
    pinned = {(c["chart"].split("/")[1], c["version"]): c for c in lock["charts"]}
    required = set(pinned)
    seen = set()
    for archive in sorted(Path(cache).glob("*/*.chart")):
        with tarfile.open(archive, "r:gz") as chart:
            # Read the archive's own <chart>/Chart.yaml, not a bundled subchart's.
            member = next(
                (m for m in chart.getmembers() if m.name.count("/") == 1 and m.name.endswith("/Chart.yaml")), None
            )
            if member is None:
                continue
            metadata = chart.extractfile(member).read().decode()
        # Chart.yaml's name/version are plain scalars in the reviewed upstream archives.
        fields = dict(
            line.split(": ", 1) for line in metadata.splitlines() if ": " in line and not line.startswith(" ")
        )
        key = fields.get("name"), fields.get("version")
        if key not in pinned:
            continue
        check.eq(
            hashlib.sha256(archive.read_bytes()).hexdigest(),
            pinned[key]["sha256"],
            "Upstream chart checksum mismatch: " + " ".join(key),
        )
        seen.add(key)
    missing = required - seen
    check.false(
        missing, "Missing pinned archives in Helm 4 cache: " + ",".join(" ".join(key) for key in sorted(missing))
    )
    print(f"Upstream lock verified: {len(seen)} pinned chart archives")
