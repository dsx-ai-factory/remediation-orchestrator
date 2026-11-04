# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Writes a small container image OCI layout for the bundle tests.

Each platform image has one deterministic tar+gzip layer holding /hello and an OCI
image config. With --index the layout's root is an OCI image index of an artifact
manifest with platform unknown/unknown, then a linux/amd64 and a linux/arm64 image. The
artifact has an empty config and one application/json layer holding the exact bytes of
the amd64 image manifest, so the same blob is reached as an opaque layer before it is
reached as a manifest; otherwise the root is the linux/amd64 image manifest. An optional
linked layer of the amd64 image lives outside the layout and must be carried by the
producer's runfiles. The image has no executable; it only gives nro_oci_bundle a real
multi-blob image graph.

Usage: image_fixture.py --layout DIR [--index] [--linked-blob FILE]
"""

import argparse
import gzip
import hashlib
import io
import json
import os
import tarfile
from pathlib import Path

ARTIFACT_TYPE = "application/vnd.nvidia.nro.test.artifact.v1"


def encode(value):
    return json.dumps(value, separators=(",", ":")).encode()


def add(blobs, media_type, data):
    digest = hashlib.sha256(data).hexdigest()
    (blobs / digest).write_bytes(data)
    return {"mediaType": media_type, "digest": "sha256:" + digest, "size": len(data)}


def layer(architecture):
    content = f"hello from linux/{architecture}\n".encode()
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.PAX_FORMAT) as tar:
        info = tarfile.TarInfo("hello")
        info.size, info.mode = len(content), 0o644
        tar.addfile(info, io.BytesIO(content))
    tar_bytes = raw.getvalue()
    return gzip.compress(tar_bytes, mtime=0), "sha256:" + hashlib.sha256(tar_bytes).hexdigest()


def image(blobs, architecture):
    compressed, diff_id = layer(architecture)
    config = {
        "architecture": architecture,
        "os": "linux",
        "rootfs": {"type": "layers", "diff_ids": [diff_id]},
    }
    manifest = {
        "schemaVersion": 2,
        "mediaType": "application/vnd.oci.image.manifest.v1+json",
        "config": add(blobs, "application/vnd.oci.image.config.v1+json", encode(config)),
        "layers": [add(blobs, "application/vnd.oci.image.layer.v1.tar+gzip", compressed)],
    }
    descriptor = add(blobs, manifest["mediaType"], encode(manifest))
    descriptor["platform"] = {"architecture": architecture, "os": "linux"}
    return descriptor, manifest


def artifact(blobs, manifest):
    """An unknown-platform artifact whose only layer is manifest's bytes."""
    document = {
        "schemaVersion": 2,
        "mediaType": "application/vnd.oci.image.manifest.v1+json",
        "artifactType": ARTIFACT_TYPE,
        "config": add(blobs, "application/vnd.oci.empty.v1+json", b"{}"),
        "layers": [add(blobs, "application/json", (blobs / manifest["digest"].split(":")[1]).read_bytes())],
    }
    descriptor = add(blobs, document["mediaType"], encode(document))
    descriptor["artifactType"] = ARTIFACT_TYPE
    descriptor["platform"] = {"architecture": "unknown", "os": "unknown"}
    return descriptor


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--layout", required=True, type=Path)
    parser.add_argument("--index", action="store_true")
    parser.add_argument("--linked-blob", type=Path)
    args = parser.parse_args()
    blobs = args.layout / "blobs" / "sha256"
    blobs.mkdir(parents=True)
    (args.layout / "oci-layout").write_bytes(encode({"imageLayoutVersion": "1.0.0"}))
    amd64, amd64_manifest = image(blobs, "amd64")
    if args.index:
        index = {
            "schemaVersion": 2,
            "mediaType": "application/vnd.oci.image.index.v1+json",
            "manifests": [artifact(blobs, amd64), amd64, image(blobs, "arm64")[0]],
        }
        root = add(blobs, index["mediaType"], encode(index))
    else:
        root = {key: value for key, value in amd64.items() if key != "platform"}
    if args.linked_blob:
        blob = blobs / amd64_manifest["layers"][0]["digest"].split(":")[1]
        blob.replace(args.linked_blob)
        blob.symlink_to(os.path.relpath(args.linked_blob, blob.parent))
    layout_index = {"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": [root]}
    (args.layout / "index.json").write_bytes(encode(layout_index))


if __name__ == "__main__":
    main()
