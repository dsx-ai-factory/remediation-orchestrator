#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Print `module@version` for each module declared in go.mod, one per line.

Feeds `go mod download <list>` in the license-check CI job. We list explicit
modules rather than `go mod download all`, which fails trying to resolve
in-repo replace-only modules.

Besides `require` entries, versioned `replace` targets are also emitted so
the module cache contains the versions the build actually resolves to (e.g.
fork pins); the third-party-notices projection step reads those from the
cache. Local directory replace targets, and the modules they replace, are
skipped.
"""

from __future__ import annotations

import os
import re
import sys


def _replace_target(clause: str) -> str | None:
    """Return `new@version` for a replace clause (`old [v] => new v`), or
    None when the target is a local directory (no version)."""
    clause = re.sub(r"//.*$", "", clause)
    if "=>" not in clause:
        return None
    rhs = clause.split("=>", 1)[1].strip()
    m = re.match(r"(\S+)\s+(v\S+)", rhs)
    if not m or m.group(1).startswith((".", "/")):
        return None
    return f"{m.group(1)}@{m.group(2)}"


def _local_replace_source(clause: str) -> str | None:
    """Return the replaced module path when a replace clause points at a local
    directory, which `go mod download` cannot fetch."""
    clause = re.sub(r"//.*$", "", clause)
    if "=>" not in clause:
        return None
    lhs, rhs = (side.strip() for side in clause.split("=>", 1))
    if not rhs.startswith((".", "/")):
        return None
    return lhs.split()[0]


def list_modules(gomod_path: str) -> list[str]:
    mods: dict[str, str] = {}
    replace_targets: set[str] = set()
    local_replaced: set[str] = set()
    in_require = False
    in_replace = False
    with open(gomod_path) as f:
        for line in f:
            s = line.strip()
            if s.startswith("require ("):
                in_require = True
                continue
            if s.startswith("replace ("):
                in_replace = True
                continue
            if s == ")":
                in_require = False
                in_replace = False
                continue
            if s.startswith("require "):
                m = re.match(r"(\S+)\s+(v\S+)", s[len("require ") :])
                if m:
                    mods[m.group(1)] = m.group(2)
                continue
            if s.startswith("replace "):
                target = _replace_target(s[len("replace ") :])
                if target:
                    replace_targets.add(target)
                local = _local_replace_source(s[len("replace ") :])
                if local:
                    local_replaced.add(local)
                continue
            if in_require:
                s = re.sub(r"//.*$", "", s).strip()
                m = re.match(r"(\S+)\s+(v\S+)", s)
                if m:
                    mods[m.group(1)] = m.group(2)
                continue
            if in_replace:
                target = _replace_target(s)
                if target:
                    replace_targets.add(target)
                local = _local_replace_source(s)
                if local:
                    local_replaced.add(local)
    entries = {f"{path}@{ver}" for path, ver in mods.items() if path not in local_replaced}
    entries.update(replace_targets)
    return sorted(entries)


def main(argv=None) -> int:
    argv = sys.argv[1:] if argv is None else argv
    gomod = argv[0] if argv else "go.mod"
    if not os.path.isfile(gomod):
        print(f"ERROR: {gomod} not found", file=sys.stderr)
        return 2
    for entry in list_modules(gomod):
        print(entry)
    return 0


if __name__ == "__main__":
    sys.exit(main())
