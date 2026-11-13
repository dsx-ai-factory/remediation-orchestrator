# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Runtime of the nro_oci_publish launcher, using attest.py's subject and signing checks.

Contract, including the order of checks and the tag conflict rules: the nro_oci_publish
section of docs/reference/bazel-rules.md.
"""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

from attest import (
    Refused,
    attest_blob,
    bundle_inputs,
    check_subject,
    enter_working_directory,
    flag_name,
    refuse_managed,
)
from oci_spec import ROLE, SHA256, TAG, TITLE, VERSION, default_bundle_tag, version_tag


class Parser(argparse.ArgumentParser):
    def error(self, message):
        raise Refused(message)


def parser():
    parser = Parser(
        prog="nro_oci_publish",
        allow_abbrev=False,
        description="Publishes the bundle's image and charts, and optionally its root, to OCI registries.",
        epilog="With --sign, the arguments after -- go to cosign attest-blob, as with nro_oci_attest.",
    )
    parser.add_argument("--registry", help="default destination prefix, such as registry.example.com/team")
    parser.add_argument("--image-repository", help="image repository; default <registry>/remediation-orchestrator")
    parser.add_argument("--image-tag", help="image tag; default the charts' shared version with + as _")
    parser.add_argument("--chart-prefix", help="prefix of each chart repository; default <registry>/charts")
    parser.add_argument("--bundle-repository", help="also push the bundle root to this repository")
    parser.add_argument(
        "--bundle-tag",
        help=(
            "bundle root tag; default the charts' shared version with + as _, then -bundled with an image"
            " or -charts without, then the -<hex> of a digest-derived version; independent of --image-tag"
        ),
    )
    parser.add_argument("--plain-http", action="store_true", help="use HTTP instead of HTTPS")
    parser.add_argument("--registry-config", help="ORAS authentication file")
    parser.add_argument("--force", action="store_true", help="overwrite tags that hold other digests")
    parser.add_argument("--dry-run", action="store_true", help="print the plan; contact no registry, sign nothing")
    parser.add_argument("--summary-json", help="write the published references and digests to this file")
    parser.add_argument("--sign", action="store_true", help="sign the provenance statement first")
    return parser


def sigstore_bundle(arguments):
    """The --bundle path among Cosign arguments, or None.

    Any token that spells --bundle counts, even one Cosign would read as another flag's
    value, so more than one is refused rather than guessing which file Cosign writes.
    """
    positions = [number for number, argument in enumerate(arguments) if flag_name(argument) == "bundle"]
    if len(positions) > 1:
        raise Refused("give Cosign's --bundle only once after --, so the signature path is unambiguous")
    if not positions:
        return None
    argument = arguments[positions[0]]
    if "=" in argument:
        return argument.split("=", 1)[1]
    return arguments[positions[0] + 1] if positions[0] + 1 < len(arguments) else None


def check_signed(path, statement):
    """The Sigstore bundle at path holds a DSSE envelope of the statement."""
    try:
        envelope = json.loads(Path(path).read_bytes())["dsseEnvelope"]
        signed = base64.b64decode(envelope["payload"])
    except (OSError, ValueError, KeyError, TypeError) as error:
        raise Refused(f"cosign wrote no Sigstore bundle with a DSSE envelope at {path}: {error}") from None
    if signed != statement.read_bytes():
        raise Refused(f"the Sigstore bundle at {path} does not sign this bundle's provenance statement")


def file_identity(path):
    """The (st_ino, st_mtime_ns, st_size) of path, or None when it does not exist."""
    try:
        stat = os.stat(path)
    except FileNotFoundError:
        return None
    return stat.st_ino, stat.st_mtime_ns, stat.st_size


# A rejected value is never echoed: a mistyped repository or tag can hold registry
# credentials, and the launcher's output lands in terminals and CI logs.
NOT_SHOWN = "the rejected value is not shown because it can hold credentials"


def repository(value, flag, prefix=False):
    """A repository, or with prefix a registry host alone too, with no scheme, tag or digest."""
    value = value.rstrip("/")
    host, *path = value.split("/")
    if (
        not host
        or "://" in value
        or "@" in host
        or (not path and not prefix)
        or any(not part or ":" in part or "@" in part for part in path)
    ):
        raise Refused(f"{flag} must be a repository without scheme, credentials, tag or digest; {NOT_SHOWN}")
    return value


def tag(value, what):
    if not TAG.fullmatch(value):
        raise Refused(f"{what} is not a valid OCI tag; {NOT_SHOWN}")
    return value


class Destination:
    def __init__(self, kind, repository, tag, digest, name=None, version=None):
        self.kind, self.repository, self.tag, self.digest = kind, repository, tag, digest
        self.name, self.version = name, version
        self.status = None

    @property
    def reference(self):
        return f"{self.repository}:{self.tag}"


def plan(args, root, index):
    """The destinations in push order: the image, each chart, then the bundle root."""
    children = index.get("manifests", [])
    images = [child for child in children if child.get("annotations", {}).get(ROLE) == "image"]
    charts = [child for child in children if child.get("annotations", {}).get(ROLE) == "chart"]
    if len(images) > 1 or len(images) + len(charts) != len(children):
        raise Refused(f"{root} has children without a chart or image role, or more than one image")
    versions = {child["annotations"].get(VERSION) for child in charts}
    shared = versions.pop() if len(versions) == 1 and None not in versions else None
    registry = repository(args.registry, "--registry", prefix=True) if args.registry else None

    def default(flag, value):
        if registry is None:
            raise Refused(f"--registry is required without {flag}")
        return f"{registry}/{value}"

    def default_tag(flag, value):
        if shared is None:
            raise Refused(f"the charts do not share one version; give {flag}")
        return tag(value(shared), f"the default {flag.removeprefix('--')}")

    destinations = []
    if not images and (args.image_repository or args.image_tag):
        raise Refused("--image-repository and --image-tag need a bundle with an image")
    if images:
        image_repository = repository(
            args.image_repository or default("--image-repository", "remediation-orchestrator"), "--image-repository"
        )
        image_tag = tag(args.image_tag, "--image-tag") if args.image_tag else default_tag("--image-tag", version_tag)
        destinations.append(Destination("image", image_repository, image_tag, images[0]["digest"]))
    prefix = (
        repository(args.chart_prefix, "--chart-prefix", prefix=True)
        if args.chart_prefix
        else default("--chart-prefix", "charts")
    )
    for child in charts:
        name, version = child["annotations"].get(TITLE), child["annotations"].get(VERSION)
        if not name or not version:
            raise Refused(f"chart child {child['digest']} has no {TITLE} or {VERSION} annotation")
        chart_tag = tag(version_tag(version), f"the {name} chart version")
        destinations.append(Destination("chart", f"{prefix}/{name}", chart_tag, child["digest"], name, version))
    if args.bundle_repository:
        bundle_tag = (
            tag(args.bundle_tag, "--bundle-tag")
            if args.bundle_tag
            else default_tag(
                "--bundle-tag", lambda version: default_bundle_tag(version, images[0]["digest"] if images else None)
            )
        )
        destinations.append(
            Destination("bundle", repository(args.bundle_repository, "--bundle-repository"), bundle_tag, root)
        )
    elif args.bundle_tag:
        raise Refused("--bundle-tag needs --bundle-repository")
    seen = {}
    for destination in destinations:
        other = seen.setdefault(destination.reference, destination)
        if other is not destination:
            raise Refused(
                f"the {other.kind} and the {destination.kind} would both be pushed to {destination.reference}"
            )
    return destinations


class Oras:
    def __init__(self, path, plain_http, registry_config):
        self.path = str(path)
        self.resolve_options = (["--plain-http"] if plain_http else []) + (
            ["--registry-config", registry_config] if registry_config else []
        )
        self.copy_options = (["--to-plain-http"] if plain_http else []) + (
            ["--to-registry-config", registry_config] if registry_config else []
        )

    def run(self, *args):
        return subprocess.run([self.path, *args], capture_output=True, text=True, stdin=subprocess.DEVNULL)

    def resolve(self, reference):
        """The digest a tag holds, or None when the registry has no such tag or repository."""
        result = self.run("resolve", *self.resolve_options, reference)
        output = result.stdout.strip()
        if result.returncode == 0 and SHA256.fullmatch(output):
            return output
        errors = result.stderr.strip()
        if result.returncode != 0 and re.search(rf"{re.escape(reference)}: not found$", errors):
            return None
        raise Refused(f"oras resolve {reference} failed: {errors or output}")

    def copy(self, layout, digest, reference):
        result = self.run("cp", "--from-oci-layout", *self.copy_options, f"{layout}@{digest}", reference)
        if result.returncode != 0:
            raise Refused(f"oras cp to {reference} failed: {(result.stderr or result.stdout).strip()}")

    def fetch_manifest(self, reference):
        """The exact bytes a digest-qualified manifest reference serves; refuses one the registry cannot serve."""
        # Binary capture: text mode would normalize the bytes this caller hashes.
        command = [self.path, "manifest", "fetch", *self.resolve_options, "--output", "-", reference]
        result = subprocess.run(command, capture_output=True, stdin=subprocess.DEVNULL)
        if result.returncode != 0:
            raise Refused(f"oras manifest fetch {reference} failed: {result.stderr.decode(errors='replace').strip()}")
        return result.stdout


def verify_image(client, layout, destination):
    """Requires the image repository to serve the expected root and every non-unknown platform manifest.

    Walks the expected local manifests, not remote JSON, and fetches manifests only, by digest.
    """
    pending, seen = [destination.digest], set()
    while pending:
        digest = pending.pop()
        if digest in seen:
            continue
        seen.add(digest)
        reference = f"{destination.repository}@{digest}"
        if "sha256:" + hashlib.sha256(client.fetch_manifest(reference)).hexdigest() != digest:
            raise Refused(f"{reference} serves bytes that do not match its digest")
        document = json.loads((Path(layout) / "blobs/sha256" / digest.removeprefix("sha256:")).read_bytes())
        children = document.get("manifests", [])
        pending += [child["digest"] for child in children if (child.get("platform") or {}).get("os") != "unknown"]


def summary(root, destinations, signature):
    result = {"root": root, "image": None, "charts": [], "bundle": None, "signature": signature}
    for d in destinations:
        if d.kind == "chart":
            chart = {"name": d.name, "version": d.version, "reference": f"oci://{d.repository}", "tag": d.tag}
            result["charts"].append(chart | {"digest": d.digest, "status": d.status})
        else:
            result[d.kind] = {"reference": d.reference, "digest": d.digest, "status": d.status}
    return result


def publish(*, oras, cosign, statement, layout, digest):
    """Resolves the launcher's runfile inputs, then publishes them with this process's command-line arguments."""
    layout, paths = bundle_inputs(layout=layout, oras=oras, cosign=cosign, statement=statement, digest=digest)
    publish_paths(
        oras=paths["oras"],
        cosign=paths["cosign"],
        statement=paths["statement"],
        layout=layout,
        digest=paths["digest"],
        arguments=sys.argv[1:],
    )


def parse_arguments(arguments):
    """The parsed launcher arguments, the Cosign arguments after --, and the signature path or None."""
    cosign_arguments = []
    if "--" in arguments:
        separator = arguments.index("--")
        arguments, cosign_arguments = arguments[:separator], arguments[separator + 1 :]
    args = parser().parse_args(arguments)
    signature = None
    if args.sign:
        refuse_managed(cosign_arguments, os.environ)
        signature = sigstore_bundle(cosign_arguments)
        if not signature:
            raise Refused("--sign needs Cosign's --bundle <path> after --")
    elif cosign_arguments:
        raise Refused("arguments after -- go to cosign attest-blob and need --sign")
    return args, cosign_arguments, signature


def sign(cosign, statement, cosign_arguments, signature, root):
    """Signs the provenance statement with cosign attest-blob and checks the written signature."""
    print(f"signing the provenance of bundle root {root} with cosign attest-blob", file=sys.stderr)
    before = file_identity(signature)
    status = attest_blob(cosign, statement, cosign_arguments)
    if status != 0:
        raise Refused(f"cosign attest-blob failed with exit status {status}; nothing was published")
    after = file_identity(signature)
    if after is None or after == before:
        raise Refused(f"cosign attest-blob exited 0 but did not write {signature}; nothing was published")
    check_signed(signature, statement)


def preflight(client, layout, destinations, force):
    """Sets each destination's status from what its tag holds; refuses conflicts without force.

    Then verifies an image that its tag already holds, before any copy, so a damaged one is never repaired.
    """
    conflicts = []
    for destination in destinations:
        existing = client.resolve(destination.reference)
        if existing is None:
            destination.status = "pushed"
        elif existing == destination.digest:
            destination.status = "unchanged"
        else:
            destination.status = "overwritten"
            conflicts.append(f"{destination.reference} holds {existing}, not {destination.digest}")
    if conflicts and not force:
        raise Refused(
            "nothing was published; these tags hold other digests (--force overwrites them): " + "; ".join(conflicts)
        )
    for destination in destinations:
        if destination.kind == "image" and destination.status == "unchanged":
            verify_image(client, layout, destination)


def copy_all(client, layout, destinations):
    """Copies each destination that is not unchanged and checks that its tag then holds the digest.

    A copied image is verified before any later destination is copied.
    """
    for destination in destinations:
        if destination.status != "unchanged":
            client.copy(layout, destination.digest, destination.reference)
            pushed = client.resolve(destination.reference)
            if pushed != destination.digest:
                raise Refused(f"{destination.reference} resolves to {pushed} after the copy, not {destination.digest}")
            if destination.kind == "image":
                verify_image(client, layout, destination)
        print(f"{destination.kind} {destination.reference} {destination.digest} {destination.status}")


def print_plan(destinations, signature):
    """Prints each destination and any signature that a dry run would publish, without contacting a registry."""
    for destination in destinations:
        print(f"plan {destination.kind}: {destination.digest} -> {destination.reference}")
    if signature:
        print(f"plan signature: cosign attest-blob writes {signature}")


def publish_paths(*, oras, cosign, statement, layout, digest, arguments):
    """Publishes a bundle from explicit paths; arguments are the launcher's command-line arguments.

    cosign may be None for a caller that never passes --sign.
    """
    root, index = check_subject(statement, layout, digest)
    args, cosign_arguments, signature = parse_arguments(arguments)
    destinations = plan(args, root, index)

    enter_working_directory()
    if signature and args.summary_json and Path(args.summary_json).resolve() == Path(signature).resolve():
        raise Refused("--summary-json and Cosign's --bundle must name different files")
    if args.dry_run:
        print_plan(destinations, signature)
        return
    if args.sign:
        sign(cosign, statement, cosign_arguments, signature, root)

    client = Oras(oras, args.plain_http, args.registry_config)
    preflight(client, layout, destinations, args.force)
    copy_all(client, layout, destinations)
    if args.summary_json:
        path = Path(args.summary_json)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(summary(root, destinations, signature), indent=2) + "\n")


def launch(*, bundle, oras, cosign, statement, layout, digest):
    """Entry point of a generated launcher; the keyword arguments other than bundle are runfiles paths."""
    try:
        publish(oras=oras, cosign=cosign, statement=statement, layout=layout, digest=digest)
    except (Refused, OSError, ValueError) as error:
        print(f"nro_oci_publish {bundle}: {error}", file=sys.stderr)
        sys.exit(1)
