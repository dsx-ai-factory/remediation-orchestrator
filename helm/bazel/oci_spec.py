# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""The bundle format's shared identifiers, version and tag rules, and the single-root layout reader."""

import json
import re

INDEX = "application/vnd.oci.image.index.v1+json"
BUNDLE_TYPE = "application/vnd.nvidia.nro.bundle.v1"
ROLE = "com.nvidia.nro.bundle.role"
TITLE = "org.opencontainers.image.title"
VERSION = "org.opencontainers.image.version"
STATEMENT_TYPE = "https://in-toto.io/Statement/v1"
SLSA_PROVENANCE = "https://slsa.dev/provenance/v1"
SHA256 = re.compile(r"sha256:([0-9a-f]{64})")
# The OCI distribution tag grammar.
TAG = re.compile(r"[A-Za-z0-9_][A-Za-z0-9._-]{0,127}")
# The semver.org version grammar, with ASCII classes.
SEMVER = re.compile(
    r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    r"(?:-(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?"
    r"(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"
)


def version_tag(version):
    """The OCI tag of a chart version: Helm's convention writes + as _, which tags cannot hold."""
    return version.replace("+", "_")


def digest_version(version, digest):
    """version with the pre-release identifier <64 hex> of digest, before any build metadata."""
    release, plus, build = version.partition("+")
    return release + ("." if "-" in release else "-") + digest.removeprefix("sha256:") + plus + build


def default_bundle_tag(version, image_digest=None):
    """The default bundle root tag of charts that share version: its tag form, then -bundled
    for a bundle with an image or -charts for a chart-only bundle.

    For a digest_version of image_digest, the base version's tag form, then -bundled, then
    -<64 hex>, so the digest stays last.
    """
    if not image_digest:
        return version_tag(version) + "-charts"
    release, plus, build = version.partition("+")
    suffix = ""
    hex_digits = image_digest.removeprefix("sha256:")
    for separator in ("-", "."):
        if release.endswith(separator + hex_digits):
            release, suffix = release.removesuffix(separator + hex_digits), "-" + hex_digits
            break
    return version_tag(release + plus + build) + "-bundled" + suffix


def read_root(layout):
    """The single manifest descriptor that an OCI image layout's index.json names.

    Raises ValueError unless layout is an OCI image layout 1.0.0 whose index.json names
    exactly one manifest.
    """
    try:
        version = json.loads((layout / "oci-layout").read_bytes()).get("imageLayoutVersion")
        index = json.loads((layout / "index.json").read_bytes())
    except (OSError, ValueError, AttributeError) as error:
        raise ValueError(f"{layout} is not an OCI image layout: {error}") from None
    if version != "1.0.0":
        raise ValueError(f"{layout}: unsupported oci-layout version {version!r}")
    manifests = index.get("manifests") if isinstance(index, dict) else None
    if not isinstance(manifests, list) or len(manifests) != 1 or not isinstance(manifests[0], dict):
        count = len(manifests) if isinstance(manifests, list) else 0
        raise ValueError(f"{layout}: index.json must name exactly one manifest, names {count}")
    return manifests[0]
