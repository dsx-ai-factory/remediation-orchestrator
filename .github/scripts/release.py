#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Release candidates and source publication for the projected GitHub repository."""

import argparse
import json
import os
import re
import subprocess
import tempfile
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


VERSION = r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
TAG = re.compile(rf"v{VERSION}(?:-rc\.([1-9][0-9]*))?\Z")
BRANCH = re.compile(rf"release/{VERSION}\Z")


def parse_tag(tag):
    match = TAG.fullmatch(tag)
    if not match:
        raise ValueError("expected vX.Y.Z or vX.Y.Z-rc.N")
    return ".".join(match.groups()[:3]), int(match[4]) if match[4] else None


def git(*args):
    return subprocess.run(["git", *args], check=True, text=True, capture_output=True).stdout.strip()


def ancestor(before, after):
    result = subprocess.run(["git", "merge-base", "--is-ancestor", before, after], capture_output=True)
    if result.returncode not in (0, 1):
        raise RuntimeError("could not inspect release ancestry")
    return result.returncode == 0


class GitHub:
    def __init__(self):
        self.repo = os.environ["GITHUB_REPOSITORY"]
        self.token = os.environ["GH_TOKEN"]
        if not self.token:
            raise ValueError("GH_TOKEN must be configured")
        self.url = f"{os.environ['GITHUB_API_URL']}/repos/{self.repo}"

    def request(self, method, path, payload=None, missing_ok=False):
        request = urllib.request.Request(
            self.url + path,
            data=json.dumps(payload).encode() if payload is not None else None,
            headers={
                "Authorization": f"Bearer {self.token}",
                "Accept": "application/vnd.github+json",
                "Content-Type": "application/json",
            },
            method=method,
        )
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                return None if response.status == 204 else json.load(response)
        except urllib.error.HTTPError as error:
            if missing_ok and error.code == 404:
                return None
            raise RuntimeError(f"GitHub {method} {path}: HTTP {error.code}") from error

    def ref(self, name):
        value = self.request("GET", "/git/ref/" + urllib.parse.quote(name, safe="/"), missing_ok=True)
        if value is None:
            return None
        obj = value["object"]
        while obj["type"] == "tag":
            obj = self.request("GET", "/git/tags/" + obj["sha"])["object"]
        if obj["type"] != "commit":
            raise ValueError(f"{name} must refer to a commit")
        return obj["sha"]

    def ensure_ref(self, name, sha):
        existing = self.ref(name)
        if existing is not None:
            if existing != sha:
                raise ValueError(f"{name} already points to a different commit")
            return
        self.request("POST", "/git/refs", {"ref": "refs/" + name, "sha": sha})

    def pages(self, path):
        for page in range(1, 10000):
            values = self.request("GET", f"{path}{'&' if '?' in path else '?'}per_page=100&page={page}")
            yield from values
            if len(values) < 100:
                return
        raise RuntimeError("GitHub pagination limit exceeded")


def release_tags():
    tags = []
    for tag in git("tag", "--list", "v*").splitlines():
        if TAG.fullmatch(tag):
            tags.append((tag, *parse_tag(tag)))
    return tags


def validate_candidate(api, tag):
    version, rc = parse_tag(tag)
    if rc is None:
        raise ValueError("promotion requires an existing release-candidate tag")
    sha = api.ref("tags/" + tag)
    branch_sha = api.ref("heads/release/" + version)
    first = api.ref(f"tags/v{version}-rc.1")
    if not sha or not branch_sha or not first:
        raise ValueError("release candidate, first candidate, and release branch must exist")
    if not ancestor(first, sha) or not ancestor(sha, branch_sha):
        raise ValueError("candidate is outside its release branch history")
    return version, sha


def prepare(api, tag):
    version, rc = parse_tag(tag)
    sha = api.ref("tags/" + tag)
    if not sha:
        raise ValueError("the selected tag does not exist")
    if rc is not None:
        branch = "heads/release/" + version
        if api.ref(branch) is None:
            if rc != 1:
                raise ValueError("the first release candidate must be rc.1")
            if api.ref("tags/v" + version):
                raise ValueError("cannot start a candidate branch for a stable version")
            main = api.ref("heads/main")
            if not main or not ancestor(sha, main):
                raise ValueError("the first release candidate must belong to main")
            api.ensure_ref(branch, sha)
        validate_candidate(api, tag)
        return {"tag": tag, "version": version, "sha": sha}
    candidates = [
        name
        for name, base, number in release_tags()
        if base == version and number is not None and api.ref("tags/" + name) == sha
    ]
    if not candidates:
        raise ValueError("stable tag must identify an existing release candidate")
    validate_candidate(api, candidates[0])
    previous = []
    for release in api.pages("/releases"):
        name = release["tag_name"]
        if release["draft"] or release["prerelease"] or not TAG.fullmatch(name):
            continue
        base, number = parse_tag(name)
        if number is None and tuple(map(int, base.split("."))) < tuple(map(int, version.split("."))):
            previous_sha = api.ref("tags/" + name)
            if previous_sha and ancestor(previous_sha, sha):
                previous.append((tuple(map(int, base.split("."))), name))
    return {
        "tag": tag,
        "version": version,
        "sha": sha,
        "previous_tag": max(previous)[1] if previous else "",
    }


def select_candidate(api, tag):
    version, sha = validate_candidate(api, tag)
    if any(r["tag_name"] == "v" + version and not r["draft"] for r in api.pages("/releases")):
        raise ValueError("this version has already been published")
    return {"version": version, "sha": sha}


def check_candidate(api, tag):
    version, rc = parse_tag(tag)
    if rc is None:
        raise ValueError("candidate checks require an RC tag")
    if api.ref("tags/v" + version):
        raise ValueError("stable release branches are closed")
    result = prepare(api, tag)
    if rc > 1:
        previous = api.ref(f"tags/v{version}-rc.{rc - 1}")
        if not previous or not ancestor(previous, result["sha"]):
            raise ValueError("RC tags must be sequential and follow the previous candidate")
    for workflow in (
        "ci.yml",
        "helm.yml",
        "minislurm.yml",
        "license-check.yml",
        "license-headers.yml",
        "secret-scan.yml",
        "codeql.yml",
    ):
        api.request("POST", f"/actions/workflows/{workflow}/dispatches", {"ref": tag})
    return result


def promote(api, tag, expected_sha):
    selected = select_candidate(api, tag)
    version, sha = selected["version"], selected["sha"]
    if not expected_sha or sha != expected_sha:
        raise ValueError("candidate changed after it was selected for promotion")
    stable = "v" + version
    catalog_ref = sha
    entry = git("ls-tree", sha, "--", "MODULES.md").split()
    if not entry or entry[0] not in {"100644", "100755"}:
        if not api.ref("tags/" + stable):
            raise ValueError("release candidate must contain a regular MODULES.md file")
        # Old tags stay fixed; retry notes link to the trusted helper revision.
        catalog_ref = git("rev-parse", "HEAD")
        entry = git("ls-tree", catalog_ref, "--", "MODULES.md").split()
        if not entry or entry[0] not in {"100644", "100755"}:
            raise ValueError("trusted workflow revision must contain a regular MODULES.md file")
    api.ensure_ref("tags/" + stable, sha)
    result = prepare(api, stable)
    result["catalog_ref"] = catalog_ref
    return result


def candidate(api, branch, sha):
    if not BRANCH.fullmatch(branch):
        raise ValueError("expected release/X.Y.Z branch")
    version = branch.removeprefix("release/")
    if api.ref("tags/v" + version):
        return {}
    first = api.ref(f"tags/v{version}-rc.1")
    if not first:
        return {}
    if sha != first and ancestor(sha, first):
        return {}
    tip = api.ref("heads/" + branch)
    if not tip or not ancestor(first, sha) or not ancestor(sha, tip):
        raise ValueError("branch must be initialized by its rc.1 tag")
    tags = [(name, number) for name, base, number in release_tags() if base == version and number is not None]
    for name, _ in tags:
        if api.ref("tags/" + name) == sha:
            return {"tag": name}
    latest = max(tags, key=lambda item: item[1])
    previous_sha = api.ref("tags/" + latest[0])
    if not ancestor(previous_sha, sha):
        return {}
    number = latest[1] + 1
    tag = f"v{version}-rc.{number}"
    api.ensure_ref("tags/" + tag, sha)
    return {"tag": tag}


def source_sbom(sha, tag, trivy, output):
    """Inventory only the approved Git tree, independent of the working tree."""
    version, _ = parse_tag(tag)
    if not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise ValueError("SBOM generation requires the approved commit SHA")
    output = Path(output).resolve()
    trivy = str(Path(trivy).resolve())
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory)
        source = root / "remediation-orchestrator"
        source.mkdir()
        with (root / "source.tar").open("w+b") as archive:
            subprocess.run(["git", "archive", "--format=tar", sha], stdout=archive, check=True)
            archive.seek(0)
            subprocess.run(["tar", "-xf", "-", "-C", str(source)], stdin=archive, check=True)
        raw = root / "sbom.cdx.json"
        subprocess.run(
            [
                trivy,
                "fs",
                "--config",
                str(source / "tools/license_check/trivy.yaml"),
                "--skip-db-update",
                "--skip-java-db-update",
                "--offline-scan",
                "--include-dev-deps",
                "--format",
                "cyclonedx",
                "--output",
                str(raw),
                source.name,
            ],
            cwd=root,
            check=True,
        )
        sbom = json.loads(raw.read_text())
        if sbom.get("bomFormat") != "CycloneDX" or not sbom.get("components"):
            raise ValueError("Trivy must produce a non-empty CycloneDX dependency inventory")
        component = sbom["metadata"]["component"]
        component.update({"type": "application", "name": "remediation-orchestrator", "version": version})
        component.setdefault("properties", []).append({"name": "nro:source:revision", "value": sha})
        output.write_text(json.dumps(sbom, indent=2) + "\n")
    return {"sbom": str(output)}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=["check", "select", "promote", "candidate", "sbom"])
    args = parser.parse_args()
    api = None if args.command == "sbom" else GitHub()
    tag = os.environ.get("RELEASE_TAG", "")
    if args.command == "check":
        result = check_candidate(api, tag)
    elif args.command == "select":
        result = select_candidate(api, tag)
    elif args.command == "promote":
        result = promote(api, tag, os.environ.get("APPROVED_SHA", ""))
    elif args.command == "sbom":
        result = source_sbom(os.environ["APPROVED_SHA"], tag, os.environ["TRIVY_PATH"], os.environ["SBOM_OUTPUT"])
    else:
        result = candidate(api, os.environ["RELEASE_BRANCH"], os.environ["SOURCE_SHA"])
    with Path(os.environ["GITHUB_OUTPUT"]).open("a") as output:
        for key, value in result.items():
            print(f"{key}={value}", file=output)


if __name__ == "__main__":
    main()
