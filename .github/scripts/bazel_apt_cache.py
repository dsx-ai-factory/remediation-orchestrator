# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Populate or verify the download cache for the CI APT repositories."""

import hashlib
import json
import os
import re
import shutil
import subprocess
from argparse import ArgumentParser
from pathlib import Path
from tempfile import TemporaryDirectory

APT_LOCK_DIRS = (
    Path("rules/playwright/apt"),
    Path("integration/sim/sshdockersim/ssh_server/apt"),
    Path("validation/images/debian_curl/apt"),
)
TARGETS = (
    "//rules/playwright:chromium_sysroot",
    "//integration/sim/sshdockersim/ssh_server:noble",
    "//validation/images/debian_curl:jammy",
    "//validation/images/debian_curl:noble",
    "//validation/images/debian_curl:nro_apt_packages",
)
PLATFORMS = ("linux_x86_64", "linux_arm64")


def packages(lockfile):
    return json.loads(lockfile.read_text(encoding="utf-8"))["packages"]


def prepare_archive(cache, lockfiles):
    """Keep verified SHA-256 entries and their canonical ID markers.

    Returns the sorted locked digests that have no verified entry.
    """
    digests = {package["sha256"] for lock in lockfiles for package in packages(lock)}
    if not digests:
        raise ValueError("No locked APT packages")
    for digest in digests:
        if not re.fullmatch(r"[a-f0-9]{64}", digest):
            raise ValueError(f"Invalid APT lockfile SHA-256: {digest}")
    cas = cache / "content_addressable"
    sha256 = cas / "sha256"
    missing = []
    for digest in sorted(digests):
        entry = sha256 / digest
        blob = entry / "file"
        if not blob.is_file():
            missing.append(digest)
            continue
        hasher = hashlib.sha256()
        with blob.open("rb") as source:
            for chunk in iter(lambda: source.read(1024 * 1024), b""):
                hasher.update(chunk)
        if hasher.hexdigest() != digest:
            shutil.rmtree(entry)
            missing.append(digest)
    if len(missing) == len(digests):
        raise ValueError("No verified APT downloads in the cache")

    for entry in sha256.iterdir():
        if entry.name not in digests:
            shutil.rmtree(entry)
    for hash_type in cas.iterdir():
        if hash_type != sha256:
            shutil.rmtree(hash_type)
    return missing


def resolve(bazel, cache, output_base, platform, targets, downloader=None, keep_going=False):
    command = [
        bazel,
        "--batch",
        f"--output_base={output_base}",
        "build",
        "--nobuild",
        "--config=download-retries",
        f"--platforms=//platforms:{platform}",
        f"--repository_cache={cache}",
        "--repo_contents_cache=",
        "--remote_cache=",
    ]
    if downloader is not None:
        command.append(f"--downloader_config={downloader}")
    if keep_going:
        command.append("--keep_going")
    return [*command, *targets]


def warm_archive(bazel, cache, scratch):
    """Download what Bazel can and report whether the archive is complete."""
    failed = []
    for platform in PLATFORMS:
        command = resolve(bazel, cache, scratch / "seed", platform, TARGETS, keep_going=True)
        if subprocess.run(command, check=False).returncode != 0:
            failed.append(platform)
    lockfiles = [lock for directory in APT_LOCK_DIRS for lock in sorted(directory.glob("packages_*.lock.json"))]
    missing = set(prepare_archive(cache, lockfiles))
    urls = {package["sha256"]: package["urls"][0] for lock in lockfiles for package in packages(lock)}
    for digest in sorted(missing, key=urls.get):
        print(f"Missing APT download: {urls[digest]}", flush=True)
    for platform in failed:
        print(f"Bazel could not resolve every target for {platform}", flush=True)
    print(f"Prepared archive with {len(urls) - len(missing)} of {len(urls)} verified APT downloads", flush=True)
    return not missing and not failed


def verify_archive(bazel, cache, scratch):
    downloader = scratch / "block-ubuntu-snapshot"
    downloader.write_text("block snapshot.ubuntu.com\n", encoding="utf-8")
    for platform in PLATFORMS:
        subprocess.run(
            resolve(bazel, cache, scratch / "warm", platform, TARGETS, downloader),
            check=True,
        )

    # A fresh output base forces Bazel to resolve the affected repository again.
    lock = APT_LOCK_DIRS[0] / "packages_jammy_amd64.lock.json"
    package = packages(lock)[0]
    blob = cache / "content_addressable" / "sha256" / package["sha256"] / "file"
    backup = blob.with_name("verification-backup")
    blob.rename(backup)
    try:
        for probe in ("missing", "corrupt"):
            if probe == "corrupt":
                blob.write_bytes(b"corrupt verification package")
            result = subprocess.run(
                resolve(
                    bazel,
                    cache,
                    scratch / probe,
                    PLATFORMS[0],
                    TARGETS[:1],
                    downloader,
                ),
                check=False,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
            )
            if (
                result.returncode == 0
                or package["urls"][0] not in result.stdout
                or "Cache miss and no url specified" not in result.stdout
            ):
                print(result.stdout, flush=True)
                raise ValueError(f"Bazel did not reject the {probe} package as expected")
            print(f"Bazel rejected the {probe} package {package['name']}", flush=True)
    finally:
        backup.replace(blob)


def main():
    parser = ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("warm", "verify"))
    parser.add_argument("bazel", type=Path)
    parser.add_argument("cache", type=Path)
    args = parser.parse_args()

    with TemporaryDirectory(prefix="bazel-apt-cache-", dir=args.cache.parent) as temp:
        scratch = Path(temp)
        if args.mode == "verify":
            verify_archive(args.bazel, args.cache, scratch)
        else:
            complete = warm_archive(args.bazel, args.cache, scratch)
            output = os.environ.get("GITHUB_OUTPUT")
            if output:
                with open(output, "a", encoding="utf-8") as outputs:
                    outputs.write(f"complete={str(complete).lower()}\n")


if __name__ == "__main__":
    main()
