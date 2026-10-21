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

"""Release refs and reviewed backports for the projected GitHub repository."""

import argparse
import json
import os
import re
import subprocess
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


VERSION = r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
TAG = re.compile(rf"v{VERSION}(?:-rc\.([1-9][0-9]*))?\Z")
BRANCH = re.compile(rf"release/{VERSION}\Z")
RUNTIME_PREFIXES = (
    "cmd/maestro/",
    "cmd/agent/",
    "config/",
    "sdk/",
    "modules/",
    "moduleloader/",
    "schema/",
    "third_party/",
    "ui/",
    "platforms/",
    "rules/go/",
    "rules/oci/",
    "rules/swaggo/",
    "shellwrapper/",
    "validation/images/debian_curl/",
)
RUNTIME_FILES = {
    ".bazelversion",
    ".npmrc",
    ".nvmrc",
    "MODULE.bazel",
    "MODULE.bazel.lock",
    "go.mod",
    "go.sum",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
}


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
            raise ValueError("RELEASE_AUTOMATION_TOKEN must be configured")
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
                return json.load(response)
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
            api.ensure_ref(branch, sha)
        validate_candidate(api, tag)
    else:
        candidates = [
            name
            for name, base, number in release_tags()
            if base == version and number is not None and api.ref("tags/" + name) == sha
        ]
        if not candidates:
            raise ValueError("stable tag must identify an existing release candidate")
        validate_candidate(api, candidates[0])
    previous = []
    generate_notes = True
    for release in api.pages("/releases"):
        name = release["tag_name"]
        if name == tag and release.get("body"):
            generate_notes = False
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
        "prerelease": str(rc is not None).lower(),
        "previous_tag": max(previous)[1] if previous else "",
        "generate_release_notes": str(generate_notes).lower(),
    }


def promote(api, tag, expected_sha):
    version, sha = validate_candidate(api, tag)
    if not expected_sha or sha != expected_sha:
        raise ValueError("candidate changed after it was selected for promotion")
    stable = "v" + version
    api.ensure_ref("tags/" + stable, sha)
    return prepare(api, stable)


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
    is_patch = False
    for revision in git("rev-list", f"{previous_sha}..{sha}").splitlines():
        title = git("log", "-1", "--format=%s", revision)
        message = git("log", "-1", "--format=%B", revision)
        for pr in api.pages(f"/commits/{revision}/pulls"):
            if pr["merged_at"] and pr["merge_commit_sha"] == revision and pr["base"]["ref"] == branch:
                title = pr["title"]
                message += "\n" + (pr["body"] or "")
                break
        match = re.match(r"([a-z]+)(?:\([^)]+\))?(!)?:\s+", title)
        if "BREAKING CHANGE:" in message or (match and (match[2] or match[1] == "feat")):
            raise ValueError("release branches only accept patch release candidates")
        if match and match[1] in {"fix", "perf"}:
            is_patch = True
    if not is_patch:
        return {}
    files = git("diff", "--name-only", previous_sha, sha).splitlines()
    if not any(
        not path.endswith("_test.go")
        and "/testdata/" not in path
        and (path in RUNTIME_FILES or path.startswith(RUNTIME_PREFIXES))
        for path in files
    ):
        return {}
    number = latest[1] + 1
    tag = f"v{version}-rc.{number}"
    api.ensure_ref("tags/" + tag, sha)
    return {"tag": tag}


def backport(api, number):
    pr = api.request("GET", f"/pulls/{number}")
    source = pr["base"]["ref"]
    if not pr["merged"] or (source != "main" and not BRANCH.fullmatch(source)):
        raise ValueError("select a merged PR targeting main or a release branch")
    targets = {
        label["name"].removeprefix("port-to::") for label in pr["labels"] if label["name"].startswith("port-to::")
    }
    targets = sorted(
        target for target in targets if target != source and (target == "main" or BRANCH.fullmatch(target))
    )
    if not targets:
        return {}
    sha = pr["merge_commit_sha"]
    parents = git("rev-list", "--parents", "-n", "1", sha).split()[1:]
    if len(parents) == 1 and pr["commits"] > 1 and api.request("GET", "")["allow_rebase_merge"]:
        raise ValueError("multi-commit ports require squash merging with rebase merges disabled; port manually")
    if len(parents) not in (1, 2):
        raise ValueError("unsupported merge history; port manually")
    for target in targets:
        if not api.ref("heads/" + target):
            raise ValueError(f"target branch {target} does not exist")
        if target != "main" and api.ref("tags/v" + target.removeprefix("release/")):
            raise ValueError("stable release branches are closed; select the next patch version")
        branch = f"port-pr-{number}-to-{target.replace('/', '-')}"
        query = urllib.parse.urlencode({"state": "all", "head": api.repo.split("/")[0] + ":" + branch, "base": target})
        existing = api.request("GET", "/pulls?" + query)
        if existing:
            print(f"Existing backport PR: {existing[0]['html_url']} (source: {pr['html_url']})")
            continue
        if api.ref("heads/" + branch) is None:
            git("checkout", "--detach", "refs/remotes/origin/" + target)
            git("config", "user.name", "github-actions[bot]")
            git("config", "user.email", "github-actions[bot]@users.noreply.github.com")
            args = ["cherry-pick", "-x"]
            if len(parents) == 2:
                args += ["-m", "1"]
            git(*args, sha)
            git("push", "origin", f"HEAD:refs/heads/{branch}")
        result = api.request(
            "POST",
            "/pulls",
            {
                "head": branch,
                "base": target,
                "title": pr["title"],
                "body": f"Ports {pr['html_url']} to `{target}`.\n\nReview and test before merging.",
            },
        )
        print(f"Created backport PR: {result['html_url']} (source: {pr['html_url']})")
    return {}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=["prepare", "select", "promote", "candidate", "backport"])
    args = parser.parse_args()
    api = GitHub()
    tag = os.environ.get("RELEASE_TAG", "")
    if args.command == "prepare":
        result = prepare(api, tag)
    elif args.command == "select":
        version, sha = validate_candidate(api, tag)
        result = {"version": version, "sha": sha}
    elif args.command == "promote":
        result = promote(api, tag, os.environ.get("APPROVED_SHA", ""))
    elif args.command == "candidate":
        result = candidate(api, os.environ["RELEASE_BRANCH"], os.environ["SOURCE_SHA"])
    else:
        number = os.environ["PULL_NUMBER"]
        if not number.isdecimal() or int(number) < 1:
            raise ValueError("pull request number must be a positive integer")
        result = backport(api, int(number))
    with Path(os.environ["GITHUB_OUTPUT"]).open("a") as output:
        for key, value in result.items():
            print(f"{key}={value}", file=output)


if __name__ == "__main__":
    main()
