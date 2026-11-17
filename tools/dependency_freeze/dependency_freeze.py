# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0


"""Reject changes to the frozen Remediation Orchestrator dependency inputs."""

import argparse
import hashlib
import json
import subprocess
from pathlib import Path, PurePosixPath

BASELINE = "tools/dependency_freeze/baseline.json"
NAMES = {
    "go.mod",
    "go.sum",
    "go.work",
    "go.work.sum",
    "package.json",
    "package-lock.json",
    "npm-shrinkwrap.json",
    "yarn.lock",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    ".npmrc",
    ".nvmrc",
    ".bazelversion",
    "MODULE.bazel",
    "MODULE.bazel.lock",
    "WORKSPACE",
    "WORKSPACE.bazel",
    "maven_install.json",
    "pyproject.toml",
    "uv.lock",
    "Pipfile",
    "Pipfile.lock",
}
# Dependency repositories with pins outside their module manifests.
EXTRA = {
    "third_party/embedded_postgres/repositories.bzl",
    "third_party/embedded_postgres/extensions.bzl",
    "helm/bazel/upstream_charts.bzl",
    "validation/images/debian_curl/apt/packages.bzl",
}


def is_dependency_input(path):
    relative = path
    name = PurePosixPath(relative).name
    return (
        name in NAMES
        or relative in EXTRA
        or name.endswith((".MODULE.bazel", ".lock.json"))
        or name.startswith("requirements")
        and name.endswith((".txt", ".in"))
        or "/apt/" in relative
        and name.endswith((".yaml", ".yml"))
    )


def snapshot(root, paths):
    result = {}
    for path in sorted(set(paths)):
        if not is_dependency_input(path):
            continue
        source = root / path
        if source.is_symlink():
            raise ValueError(f"Dependency input must not be a symlink: {path}")
        # git ls-files also lists tracked files deleted from the working tree.
        if source.exists():
            result[path] = hashlib.sha256(source.read_bytes()).hexdigest()
    return result


def differences(expected, actual):
    return [
        f"{('added' if path not in expected else 'removed' if path not in actual else 'changed')}: {path}"
        for path in sorted(expected.keys() | actual.keys())
        if expected.get(path) != actual.get(path)
    ]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo-root", type=Path, default=Path("."))
    args = parser.parse_args()
    root = args.repo_root.resolve()
    paths = (
        subprocess.check_output(
            ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", "."],
            cwd=root,
        )
        .decode()
        .split("\0")
    )
    expected = json.loads((root / BASELINE).read_text())
    actual = snapshot(root, paths)
    if not expected:
        raise ValueError("Dependency freeze baseline must not be empty")
    changes = differences(expected, actual)
    if changes:
        print("Remediation Orchestrator dependencies are frozen:")
        print("\n".join(changes))
        print("Revert these dependency inputs. Changing the baseline requires an explicit freeze policy review.")
        return 1
    print(f"Dependency freeze verified ({len(expected)} inputs).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
