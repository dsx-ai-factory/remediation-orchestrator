# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Writes the chart OCI layouts of nro_helm_oci and the bundles of nro_oci_bundle.

Copies input graphs while checking every blob against its descriptor's sha256 digest
and size, so a missing or mismatched blob fails the action. The bundle's statement takes
every digest from the validated descriptors. Contract: docs/reference/bundle-format.md.
"""

import argparse
import hashlib
import json
import sys
from pathlib import Path

from oci_spec import (
    BUNDLE_TYPE,
    INDEX,
    ROLE,
    SHA256,
    SLSA_PROVENANCE,
    STATEMENT_TYPE,
    TAG,
    TITLE,
    VERSION,
    read_root,
    version_tag,
)

MANIFEST = "application/vnd.oci.image.manifest.v1+json"
DOCKER_LIST = "application/vnd.docker.distribution.manifest.list.v2+json"
DOCKER_MANIFEST = "application/vnd.docker.distribution.manifest.v2+json"
INDEX_TYPES = (INDEX, DOCKER_LIST)
MANIFEST_TYPES = (MANIFEST, DOCKER_MANIFEST)
IMAGE_CONFIGS = ("application/vnd.oci.image.config.v1+json", "application/vnd.docker.container.image.v1+json")
HELM_CONFIG = "application/vnd.cncf.helm.config.v1+json"
HELM_CHART = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
DESCRIPTION = "org.opencontainers.image.description"
REF_NAME = "org.opencontainers.image.ref.name"
CHUNK = 1 << 20
# Identify this bundle assembly procedure, not an authenticated builder service or SLSA level.
BUILD_TYPE = "urn:nvidia:nro:oci-bundle:v1"
BUILDER_ID = "urn:nvidia:nro:bazel:nro_oci_bundle"


class Invalid(ValueError):
    pass


def encode(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode()


def hex_of(digest):
    if not isinstance(digest, str):
        raise Invalid(f"invalid digest {digest!r}")
    match = SHA256.fullmatch(digest)
    if not match:
        raise Invalid(f"unsupported digest {digest!r}: only sha256 is supported")
    return match.group(1)


def size_of(descriptor):
    size = descriptor.get("size")
    if not isinstance(size, int) or isinstance(size, bool) or size < 0:
        raise Invalid(f"{descriptor['digest']}: invalid size {size!r}")
    return size


class Layout:
    """An OCI image layout directory being written."""

    def __init__(self, root):
        self.root = root
        self.blobs = root / "blobs" / "sha256"
        self.blobs.mkdir(parents=True, exist_ok=True)
        (root / "oci-layout").write_bytes(encode({"imageLayoutVersion": "1.0.0"}))

    def add_bytes(self, media_type, data):
        digest = "sha256:" + hashlib.sha256(data).hexdigest()
        (self.blobs / hex_of(digest)).write_bytes(data)
        return {"mediaType": media_type, "digest": digest, "size": len(data)}

    def add_file(self, media_type, path):
        hasher = hashlib.sha256()
        partial = self.blobs / ".partial"
        size = 0
        with open(path, "rb") as source, open(partial, "wb") as target:
            while chunk := source.read(CHUNK):
                hasher.update(chunk)
                size += len(chunk)
                target.write(chunk)
        digest = "sha256:" + hasher.hexdigest()
        partial.replace(self.blobs / hex_of(digest))
        return {"mediaType": media_type, "digest": digest, "size": size}

    def copy(self, source, descriptor):
        """Copies one blob from another layout, checking its digest and size."""
        name = hex_of(descriptor.get("digest"))
        size = size_of(descriptor)
        path = source / "blobs" / "sha256" / name
        actual = self.add_file(descriptor.get("mediaType"), path)
        if actual["size"] != size:
            raise Invalid(
                f"{source}: blob {descriptor['digest']} has {actual['size']} bytes, its descriptor says {size}"
            )
        if actual["digest"] != descriptor["digest"]:
            raise Invalid(f"{source}: blob {descriptor['digest']} does not match its digest")
        return self.blobs / name

    def copy_graph(self, source, descriptor, seen=None):
        """Copies descriptor's blob and everything it references, validating each edge.

        A descriptor is visited once per digest, size and traversed media type: the
        same bytes may be an opaque layer of one manifest and a traversable manifest
        elsewhere. Opaque blobs are only copied, so any other media type is one visit.
        """
        seen = set() if seen is None else seen
        media_type = descriptor.get("mediaType")
        traversed = media_type if media_type in INDEX_TYPES + MANIFEST_TYPES else None
        visit = (hex_of(descriptor.get("digest")), size_of(descriptor), traversed)
        if visit in seen:
            return
        target = self.copy(source, descriptor)
        seen.add(visit)
        if traversed is None:
            return
        document = json.loads(target.read_bytes())
        if not isinstance(document, dict) or document.get("mediaType", media_type) != media_type:
            raise Invalid(f"{source}: {descriptor['digest']} is not a {media_type}")
        if media_type in INDEX_TYPES:
            children = document.get("manifests")
            if not isinstance(children, list):
                raise Invalid(f"{source}: index {descriptor['digest']} has no manifests list")
        else:
            config, layers = document.get("config"), document.get("layers")
            if not isinstance(config, dict) or not isinstance(layers, list):
                raise Invalid(f"{source}: manifest {descriptor['digest']} lacks config or layers")
            children = [config] + layers
        if "subject" in document:
            children = children + [document["subject"]]
        for child in children:
            if not isinstance(child, dict):
                raise Invalid(f"{source}: {descriptor['digest']} holds an invalid descriptor")
            self.copy_graph(source, child, seen)

    def finish(self, descriptor, digest_file, children=()):
        """Writes index.json and the digest file; descriptor is the layout's root.

        Children are listed after the root so that tools resolving a digest
        through index.json, such as oras cp --from-oci-layout, find each child
        manifest with its graph rather than as an untyped blob.
        """
        manifests = [descriptor, *children]
        (self.root / "index.json").write_bytes(encode({"schemaVersion": 2, "mediaType": INDEX, "manifests": manifests}))
        digest_file.write_text(descriptor["digest"] + "\n")


def chart(args):
    metadata_bytes = args.metadata.read_bytes()
    metadata = json.loads(metadata_bytes)
    name, version = metadata["name"], metadata["version"]
    layout = Layout(args.layout)
    config = layout.add_bytes(HELM_CONFIG, metadata_bytes)
    layer = layout.add_file(HELM_CHART, args.archive)
    layer["annotations"] = {TITLE: f"{name}-{version}.tgz"}
    annotations = {TITLE: name, VERSION: version}
    if isinstance(metadata.get("description"), str) and metadata["description"]:
        annotations[DESCRIPTION] = metadata["description"]
    manifest = {
        "schemaVersion": 2,
        "mediaType": MANIFEST,
        "config": config,
        "layers": [layer],
        "annotations": annotations,
    }
    descriptor = layout.add_bytes(MANIFEST, encode(manifest))
    descriptor["artifactType"] = HELM_CONFIG
    tag = version_tag(version)
    if TAG.fullmatch(tag):
        descriptor["annotations"] = {REF_NAME: tag}
    layout.finish(descriptor, args.digest)


def check_image(layout, descriptor):
    """Requires an image root to reach only runnable images through its indexes.

    Index children with platform os unknown, the convention for attestation
    manifests, are copied but not required to be images.
    """
    document = json.loads((layout.blobs / hex_of(descriptor["digest"])).read_bytes())
    if descriptor["mediaType"] in INDEX_TYPES:
        manifests = []
        for child in document["manifests"]:
            if child.get("mediaType") not in INDEX_TYPES + MANIFEST_TYPES:
                continue
            platform = child.get("platform")
            if platform is not None and not isinstance(platform, dict):
                raise Invalid(
                    f"image index {descriptor['digest']}: child {child.get('digest')} platform is not an object"
                )
            if (platform or {}).get("os") != "unknown":
                manifests.append(child)
        if not manifests:
            raise Invalid(f"image index {descriptor['digest']} names no image manifest")
        for child in manifests:
            check_image(layout, child)
    else:
        config = document["config"].get("mediaType")
        if config not in IMAGE_CONFIGS:
            raise Invalid(f"{descriptor['digest']} is not a container image: config {config!r}")


def resource(name, descriptor):
    """A SLSA resource descriptor for a validated OCI descriptor."""
    return {
        "name": name,
        "digest": {"sha256": hex_of(descriptor["digest"])},
        "mediaType": descriptor["mediaType"],
        "annotations": descriptor["annotations"],
    }


def statement(parameters, descriptor, children):
    """The unsigned provenance of the bundle index descriptor and its children."""
    names = list(parameters["charts"])
    external = {"bundle": parameters["subject"], "charts": parameters["charts"]}
    if "image" in parameters:
        image = parameters["image"]
        names.append(image["name"])
        external["image"] = {"target": image["name"], "acquisition": image["acquisition"]}
    return {
        "_type": STATEMENT_TYPE,
        "subject": [{"name": parameters["subject"], "digest": {"sha256": hex_of(descriptor["digest"])}}],
        "predicateType": SLSA_PROVENANCE,
        "predicate": {
            "buildDefinition": {
                "buildType": BUILD_TYPE,
                "externalParameters": external,
                "resolvedDependencies": [resource(name, child) for name, child in zip(names, children, strict=True)],
            },
            "runDetails": {"builder": {"id": BUILDER_ID}},
        },
    }


def bundle(args):
    parameters = json.loads(args.provenance_parameters.read_bytes())
    layout = Layout(args.layout)
    children = []
    names = {}
    for source, digest_file in args.chart:
        root = read_root(source)
        if root.get("digest") != digest_file.read_text().strip():
            raise Invalid(f"{source}: index.json does not name the manifest of {digest_file}")
        layout.copy_graph(source, root)
        manifest = json.loads((layout.blobs / hex_of(root["digest"])).read_bytes())
        metadata = json.loads((layout.blobs / hex_of(manifest["config"]["digest"])).read_bytes())
        name, version = metadata["name"], metadata["version"]
        if name in names:
            raise Invalid(f"chart {name} appears twice, from {names[name]} and {source}")
        names[name] = source
        children.append(
            {
                "mediaType": MANIFEST,
                "digest": root["digest"],
                "size": root["size"],
                "artifactType": HELM_CONFIG,
                "annotations": {ROLE: "chart", TITLE: name, VERSION: version},
            }
        )
    if args.image:
        root = read_root(args.image)
        if root.get("mediaType") not in INDEX_TYPES + MANIFEST_TYPES:
            raise Invalid(f"{args.image}: root {root.get('mediaType')!r} is not an image manifest or index")
        layout.copy_graph(args.image, root)
        check_image(layout, root)
        child = {key: root[key] for key in ("mediaType", "digest", "size", "artifactType", "platform") if key in root}
        child["annotations"] = {ROLE: "image"}
        children.append(child)
    index = {"schemaVersion": 2, "mediaType": INDEX, "artifactType": BUNDLE_TYPE, "manifests": children}
    descriptor = layout.add_bytes(INDEX, encode(index))
    descriptor["artifactType"] = BUNDLE_TYPE
    layout.finish(descriptor, args.digest, children)
    args.provenance.write_bytes(encode(statement(parameters, descriptor, children)))


def main():
    parser = argparse.ArgumentParser()
    commands = parser.add_subparsers(dest="command", required=True)
    chart_parser = commands.add_parser("chart")
    chart_parser.add_argument("--archive", required=True, type=Path)
    chart_parser.add_argument("--metadata", required=True, type=Path)
    bundle_parser = commands.add_parser("bundle")
    bundle_parser.add_argument("--chart", nargs=2, action="append", default=[], type=Path)
    bundle_parser.add_argument("--image", type=Path)
    bundle_parser.add_argument("--provenance-parameters", required=True, type=Path)
    bundle_parser.add_argument("--provenance", required=True, type=Path)
    for sub in (chart_parser, bundle_parser):
        sub.add_argument("--layout", required=True, type=Path)
        sub.add_argument("--digest", required=True, type=Path)
    args = parser.parse_args()
    try:
        chart(args) if args.command == "chart" else bundle(args)
    except (ValueError, OSError) as error:
        print(f"oci.py: {error}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
