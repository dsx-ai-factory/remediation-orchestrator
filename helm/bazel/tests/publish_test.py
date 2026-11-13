# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Publishes bundles through generated nro_oci_publish launchers to a loopback registry.

The registry is a small writable OCI distribution server on 127.0.0.1 that keeps
blobs, manifests and tags per repository in memory and records every request. Like a
distribution registry, it refuses a manifest whose blobs or child manifests are not in
its repository. Nothing leaves the loopback interface. Each launcher runs as bazel run
would start it, with BUILD_WORKING_DIRECTORY naming an operator directory and the pinned
ORAS reading an empty credential store. The pinned Helm 4 and Helm 3 pull published
charts. The pinned Cosign signs offline with a throwaway key, through the publish launcher
and //:charts_bundle_attest, and its native verify-blob-attestation accepts that signature
for the bundle's root index blob.
"""

import hashlib
import io
import itertools
import json
import os
from pathlib import Path
import re
import shutil
import tarfile

from bazel.tests.registry import WRITES, Registry
from bazel.tests.support import (
    RUNFILES_DIR,
    OfflineCosign,
    blob,
    blob_path,
    bundle_outputs,
    check,
    env_layout,
    expect_failure,
    location,
    operator_env,
    run,
    statement_path,
    succeeds,
)

TMP = Path(os.environ["TEST_TMPDIR"])
OPERATOR = TMP / "operator"
HOME = TMP / "home"
ROLE = "com.nvidia.nro.bundle.role"
TITLE = "org.opencontainers.image.title"
VERSION = "org.opencontainers.image.version"


class Bundle:
    """A bundle's layout, root digest and children, from its default outputs."""

    def __init__(self, var):
        self.layout, self.digest = env_layout(var)
        self.statement = statement_path(var)
        self.root_blob = blob_path(self.layout, self.digest)
        children = json.loads(self.root_blob.read_bytes())["manifests"]
        self.images = [c for c in children if c["annotations"][ROLE] == "image"]
        self.charts = [c for c in children if c["annotations"][ROLE] == "chart"]

    def archive(self, chart):
        manifest = json.loads(blob(self.layout, chart["digest"]))
        (layer,) = manifest["layers"]
        return blob(self.layout, layer["digest"])


HELM = {"helm4": location(os.environ["HELM"]), "helm3": location(os.environ["HELM3"])}
COSIGN = location(os.environ["COSIGN"])
WITH_MANIFEST = Bundle("BUNDLE_WITH_MANIFEST")
PINNED = Bundle("BUNDLE_PINNED")
CHARTS = Bundle("CHARTS_BUNDLE")
LAUNCHERS = {
    "attest": location(os.environ["ATTEST_CHARTS"]),
    "with_manifest": location(os.environ["PUBLISH_WITH_MANIFEST"]),
    "charts": location(os.environ["PUBLISH_CHARTS"]),
    "pinned": location(os.environ["PUBLISH_PINNED"]),
}
ENV = operator_env(HOME)


def publish(launcher, *args, env=None):
    """Runs a generated launcher from TMP for the operator's directory, as bazel run would; env adds variables."""
    env = ENV | {"RUNFILES_DIR": str(RUNFILES_DIR), "BUILD_WORKING_DIRECTORY": str(OPERATOR)} | (env or {})
    return run([LAUNCHERS[launcher], *args], env=env, cwd=TMP)


def manifest_line(runfile, target):
    """One runfiles manifest line, escaped as Bazel escapes it when needed."""
    if any(c in f"{runfile}{target}" for c in " \n\\"):
        link = runfile.replace("\\", r"\b").replace("\n", r"\n").replace(" ", r"\s")
        return " " + link + " " + target.replace("\\", r"\b").replace("\n", r"\n") + "\n"
    return f"{runfile} {target}\n"


def runfiles_manifest(name, statement=CHARTS.statement, layout=CHARTS.layout):
    """A runfiles manifest of the attest launcher's inputs, with the statement or layout replaced.

    Bazel does not stage its MANIFEST into a sandboxed test, so this one maps the runfiles
    paths the launcher looks up to real paths: Cosign, the statement, the digest file, the
    layout directory as Bazel lists a tree artifact, and the repository mapping.
    RUNFILES_DIR stays for the Python bootstrap; the launcher's runfiles library prefers
    RUNFILES_MANIFEST_FILE, so its lookups use this manifest.
    """
    layout_runfile, digest_runfile, statement_runfile = bundle_outputs("CHARTS_BUNDLE")
    entries = {
        os.environ["COSIGN"]: COSIGN,
        statement_runfile: statement,
        digest_runfile: location(digest_runfile),
        layout_runfile: layout,
    }
    if (RUNFILES_DIR / "_repo_mapping").exists():
        entries["_repo_mapping"] = RUNFILES_DIR / "_repo_mapping"
    manifest = TMP / "manifests" / name
    manifest.parent.mkdir(exist_ok=True)
    lines = [manifest_line(runfile, str(target.resolve(strict=True))) for runfile, target in sorted(entries.items())]
    manifest.write_text("".join(lines))
    return {"RUNFILES_MANIFEST_FILE": str(manifest)}


def tag(version):
    return version.replace("+", "_")


def app_version(archive):
    """The appVersion in a Helm package's Chart.yaml, as Helm writes it; None without one."""
    with tarfile.open(fileobj=io.BytesIO(archive), mode="r:gz") as tar:
        (member,) = [m for m in tar.getmembers() if re.fullmatch(r"[^/]+/Chart\.yaml", m.name)]
        text = tar.extractfile(member).read().decode()
    match = re.search(r"^appVersion: (\S+)$", text, re.MULTILINE)
    return match and match.group(1).strip("'\"")


def check_published(registry, prefix, bundle, image_tag):
    """Each child is under its default destination with its digest."""
    if bundle.images:
        (image,) = bundle.images
        reference = f"{prefix}/remediation-orchestrator"
        check(registry.tag(reference, image_tag) == image["digest"], f"{reference}:{image_tag} is not the image")
    for chart in bundle.charts:
        reference = f"{prefix}/charts/{chart['annotations'][TITLE]}"
        version = tag(chart["annotations"][VERSION])
        check(registry.tag(reference, version) == chart["digest"], f"{reference}:{version} is not the chart child")


def check_lines(output, registry, expected):
    """stdout has one line per destination: kind, reference, digest and status."""
    lines = output.strip().splitlines()
    wanted = [f"{kind} {registry.host}/{reference} {digest} {status}" for kind, reference, digest, status in expected]
    check(lines == wanted, f"stdout is\n{output}\nexpected\n" + "\n".join(wanted))


def helm_pull(registry, prefix, bundle):
    """Helm 4 and Helm 3 pull each chart child by its version and get the packaged archive."""
    for (helm_name, helm), chart in itertools.product(HELM.items(), bundle.charts):
        name, version = chart["annotations"][TITLE], chart["annotations"][VERSION]
        destination = TMP / "pulled" / helm_name / prefix / name
        destination.mkdir(parents=True)
        reference = f"oci://{registry.host}/{prefix}/charts/{name}"
        pull = [helm, "pull", reference, "--version", version, "--plain-http", "--destination", destination]
        result = run(pull, env=ENV)
        succeeds(result, f"{helm_name} pull {reference} --version {version}")
        pulled = list(destination.iterdir())
        same = len(pulled) == 1 and pulled[0].read_bytes() == bundle.archive(chart)
        check(same, f"{helm_name} pulled another {name}")


def main():
    for directory in (OPERATOR / "keys", OPERATOR / "out", HOME / "docker"):
        directory.mkdir(parents=True)
    (image,) = WITH_MANIFEST.images
    (chart,) = WITH_MANIFEST.charts
    version = chart["annotations"][VERSION]
    check("+" in version, f"bundle_with_manifest's chart version {version} has no build metadata")
    image_tag = tag(version)
    name = chart["annotations"][TITLE]
    with Registry() as registry:
        host = registry.host

        # Dry run: the plan, and no registry contact.
        mark = registry.mark()
        output = succeeds(publish("with_manifest", "--registry", f"{host}/team", "--dry-run"), "dry run")
        check(registry.since(mark) == [], f"the dry run contacted the registry: {registry.since(mark)}")
        check(
            output.splitlines()
            == [
                f"plan image: {image['digest']} -> {host}/team/remediation-orchestrator:{image_tag}",
                f"plan chart: {chart['digest']} -> {host}/team/charts/{name}:{image_tag}",
            ],
            f"dry-run plan:\n{output}",
        )

        # A bundle from nro_charts_with_image_bundle: the image and the charts share one
        # digest version, each chart's appVersion is the image tag that a default run
        # pushes, and the bundle tag keeps the hex last after -bundled.
        output = succeeds(
            publish("pinned", "--registry", f"{host}/team", "--bundle-repository", f"{host}/team/bundle", "--dry-run"),
            "dry run of bundle_pinned",
        )
        (image_line,) = [line for line in output.splitlines() if line.startswith("plan image:")]
        pinned_tag = image_line.rsplit(":", 1)[1]
        (pinned_image,) = PINNED.images
        hex_digits = pinned_image["digest"].removeprefix("sha256:")
        (pinned_version,) = {c["annotations"][VERSION] for c in PINNED.charts}
        check(pinned_version.endswith("-" + hex_digits), f"{pinned_version} does not end with the image hex")
        check(pinned_tag == tag(pinned_version), f"image tag {pinned_tag} is not the chart version {pinned_version}")
        (bundle_line,) = [line for line in output.splitlines() if line.startswith("plan bundle:")]
        base = tag(pinned_version.removesuffix("-" + hex_digits))
        want_bundle = f"plan bundle: {PINNED.digest} -> {host}/team/bundle:{base}-bundled-{hex_digits}"
        check(bundle_line == want_bundle, f"bundle plan {bundle_line!r}, not {want_bundle!r}")
        for pinned_chart in PINNED.charts:
            got = app_version(PINNED.archive(pinned_chart))
            title = pinned_chart["annotations"][TITLE]
            check(got == pinned_tag, f"{title} appVersion {got!r}, not the image tag {pinned_tag}")

        # Image and chart under the default destinations, with the summary.
        args = ["--registry", f"{host}/team", "--plain-http"]
        result = publish("with_manifest", *args, "--summary-json", "out/summary.json")
        output = succeeds(result, "publishing bundle_with_manifest")
        expected = [
            ("image", f"team/remediation-orchestrator:{image_tag}", image["digest"], "pushed"),
            ("chart", f"team/charts/{name}:{image_tag}", chart["digest"], "pushed"),
        ]
        check_lines(output, registry, expected)
        check_published(registry, "team", WITH_MANIFEST, image_tag)
        helm_pull(registry, "team", WITH_MANIFEST)
        summary = json.loads((OPERATOR / "out" / "summary.json").read_bytes())
        check(
            summary
            == {
                "root": WITH_MANIFEST.digest,
                "image": {
                    "reference": f"{host}/team/remediation-orchestrator:{image_tag}",
                    "digest": image["digest"],
                    "status": "pushed",
                },
                "charts": [
                    {
                        "name": name,
                        "version": version,
                        "reference": f"oci://{host}/team/charts/{name}",
                        "tag": image_tag,
                        "digest": chart["digest"],
                        "status": "pushed",
                    }
                ],
                "bundle": None,
                "signature": None,
            },
            f"summary: {json.dumps(summary, indent=2)}",
        )

        # The same run again changes nothing.
        mark = registry.mark()
        output = succeeds(publish("with_manifest", *args), "publishing bundle_with_manifest again")
        check_lines(output, registry, [(k, r, d, "unchanged") for k, r, d, _ in expected])
        writes = [request for request in registry.since(mark) if request[0] in WRITES]
        check(writes == [], f"the identical run wrote: {writes}")
        # The unchanged image, whose root is a manifest, is verified by one fetch of its digest, without blobs.
        verified = f"/v2/team/remediation-orchestrator/manifests/{image['digest']}"
        check(("GET", verified) in registry.since(mark), f"the identical run did not fetch {verified}")
        blobs = [request for request in registry.since(mark) if "/blobs/" in request[1]]
        check(blobs == [], f"the identical run read blobs: {blobs}")

        # A resolve failure other than not found, such as a refused login on the chart
        # repository, stops the run before any write.
        registry.failures[f"broken/charts/{name}"] = 401
        mark = registry.mark()
        expect_failure(publish("with_manifest", "--registry", f"{host}/broken", "--plain-http"), "a 401")
        writes = [request for request in registry.since(mark) if request[0] in WRITES]
        check(writes == [], f"the run after a 401 wrote: {writes}")
        resolved = [path for _, path in registry.since(mark)]
        check(f"/v2/broken/charts/{name}/manifests/{image_tag}" in resolved, "no chart resolve")
        registry.failures.clear()

        # Another image under the same tag: refused before any write, then --force.
        conflict = [*args, "--image-tag", image_tag]
        mark = registry.mark()
        expect_failure(publish("pinned", *conflict), "a conflicting image tag", "--force")
        writes = [request for request in registry.since(mark) if request[0] in WRITES]
        check(writes == [], f"the refused run wrote: {writes}")
        output = succeeds(publish("pinned", *conflict, "--force"), "publishing with --force")
        (index_image,) = PINNED.images
        check(
            f"image {host}/team/remediation-orchestrator:{image_tag} {index_image['digest']} overwritten" in output,
            output,
        )
        check_published(registry, "team", PINNED, image_tag)

        # Two destinations with one reference: refused before any registry contact.
        mark = registry.mark()
        result = publish(
            "with_manifest",
            *args,
            "--bundle-repository",
            f"{host}/team/remediation-orchestrator",
            "--bundle-tag",
            image_tag,
        )
        expect_failure(result, "an image and a bundle under one reference", "would both be pushed to")
        check(registry.since(mark) == [], f"the colliding run contacted the registry: {registry.since(mark)}")

        # Image flags for a bundle without an image: refused before any registry contact.
        mark = registry.mark()
        result = publish("charts", "--registry", f"{host}/chartsonly", "--plain-http", "--image-tag", "x")
        expect_failure(result, "an image tag for a chart-only bundle", "need a bundle with an image")
        check(registry.since(mark) == [], f"the image-flag run contacted the registry: {registry.since(mark)}")

        # Rejected repositories and tags: refused before any registry contact and never
        # echoed, because a mistyped value can hold registry credentials.
        secret = "s3cr3t-token"
        credentialed = f"robot:{secret}@{host}"
        mark = registry.mark()
        for flag, value, diagnostic in (
            ("--registry", f"{credentialed}/team", "must be a repository"),
            ("--chart-prefix", f"{credentialed}/team/charts", "must be a repository"),
            ("--image-repository", f"{credentialed}/team/image", "must be a repository"),
            ("--bundle-repository", f"{credentialed}/team/bundle", "must be a repository"),
            ("--image-tag", credentialed, "is not a valid OCI tag"),
            ("--bundle-tag", credentialed, "is not a valid OCI tag"),
        ):
            flags = {"--registry": f"{host}/team", "--bundle-repository": f"{host}/team/bundle"} | {flag: value}
            result = publish("with_manifest", *itertools.chain.from_iterable(flags.items()), "--plain-http")
            output = expect_failure(result, f"a rejected {flag}", f"{flag} {diagnostic}")
            check(secret not in output, f"the rejected {flag} was echoed:\n{output}")
        check(registry.since(mark) == [], f"a rejected flag contacted the registry: {registry.since(mark)}")

        check_signing(registry)
    print("publish_test passed")


def check_attestation(signer, sign):
    """Signs //:charts_bundle's statement through its nro_oci_attest launcher.

    It signs through directory runfiles and a runfiles manifest from a working directory
    other than the operator's; managed overrides and inputs unlike the bundle are refused
    without a signature.
    """
    result = publish("attest", "--bundle", "out/directory.sigstore.json", *sign)
    succeeds(result, "signing through directory runfiles")
    check(not (TMP / "out").exists(), "the launcher wrote relative to its own working directory")
    signer.check_signed("out/directory.sigstore.json", CHARTS.statement, CHARTS.root_blob)
    # Negative control: the same signature must not verify for any other blob.
    other = signer.verify("out/directory.sigstore.json", CHARTS.layout / "index.json")
    check(other.returncode != 0, "the signature verified for the layout's index.json")
    result = publish("attest", "--bundle=out/manifest.sigstore.json", *sign, env=runfiles_manifest("signed"))
    succeeds(result, "signing through a runfiles manifest")
    signer.check_signed("out/manifest.sigstore.json", CHARTS.statement, CHARTS.root_blob)

    def expect_refused(name, args, env=None, diagnostic="is not accepted"):
        signature = OPERATOR / "out" / f"{name}.sigstore.json"
        result = publish("attest", "--bundle", f"out/{name}.sigstore.json", *args, *sign, env=env)
        expect_failure(result, name, "nro_oci_attest", diagnostic)
        check(not signature.exists(), f"{name}: {signature} was written")

    # Overrides of the managed statement are refused before Cosign runs.
    shutil.copyfile(CHARTS.statement, OPERATOR / "other-statement.json")
    other = hashlib.sha256(b"other").hexdigest()
    for name, args in {
        "statement": ["--statement", "other-statement.json"],
        "predicate": ["--predicate", "other-statement.json"],
        "type": ["--type=custom"],
        "hash": ["--hash", other],
        "bundle-format": ["--new-bundle-format=false"],
    }.items():
        expect_refused(name, args)
    # Cosign reads the same flags from COSIGN_* variables; this one would write a legacy signature file.
    expect_refused("bundle-format-env", [], {"COSIGN_NEW_BUNDLE_FORMAT": "false"})

    # Runfiles that pair the launcher with a mismatched statement or layout.
    for name, change, diagnostic in (
        ("wrong-subject", lambda s: s["subject"][0]["digest"].update(sha256=other), "is not the bundle root"),
        ("wrong-predicate", lambda s: s.update(predicateType="https://slsa.dev/provenance/v0.2"), "predicate type"),
    ):
        statement = json.loads(CHARTS.statement.read_bytes())
        change(statement)
        path = TMP / f"{name}.json"
        path.write_text(json.dumps(statement))
        expect_refused(name, [], runfiles_manifest(name, statement=path), diagnostic)
    layout = TMP / "changed-root"
    shutil.copytree(CHARTS.layout, layout, copy_function=shutil.copyfile)
    root = blob_path(layout, CHARTS.digest)
    root.write_bytes(root.read_bytes().replace(b'"schemaVersion":2', b'"schemaVersion": 2', 1))
    check(root.read_bytes() != CHARTS.root_blob.read_bytes(), "the changed root blob is unchanged")
    expect_refused("changed-root", [], runfiles_manifest("changed-root", layout=layout), "does not match the digest")


def check_signing(registry):
    """Signing first, offline, in the same run; refusals and failures sign and push nothing."""
    signer = OfflineCosign(COSIGN, cwd=OPERATOR, env=ENV)
    sign = signer.prepare()
    check_attestation(signer, sign)
    # A chart-only bundle: the host-only --chart-prefix and --bundle-repository, which pushes the root.
    bundle_repository = f"{registry.host}/chartsonly/bundle"
    target = ["--chart-prefix", registry.host, "--bundle-repository", bundle_repository, "--plain-http"]
    signed = [*target, "--summary-json", "out/signed.json", "--sign", "--"]
    mark = registry.mark()
    result = publish("charts", *signed, "--bundle", "out/refused.sigstore.json", "--type", "custom", *sign)
    expect_failure(result, "a refused Cosign argument", "is not accepted")
    failed = ["--bundle", "out/failed.sigstore.json", "--key", "keys/missing.key"]
    result = publish("charts", *signed, *failed, "--signing-config", "offline-signing-config.json")
    expect_failure(result, "a failed signing", "cosign attest-blob failed")
    # Two candidate signature paths are refused instead of guessing which one Cosign writes.
    ambiguous = ["--bundle", "out/ambiguous.sigstore.json", "--bundle", "out/other.sigstore.json", *sign]
    expect_failure(publish("charts", *signed, *ambiguous), "two --bundle options", "--bundle only once")
    check(not (OPERATOR / "out" / "ambiguous.sigstore.json").exists(), "the ambiguous run signed")
    # The summary would overwrite the signature, here through an absolute path to the same file.
    alias = OPERATOR / "out" / "alias.json"
    aliased = ["--summary-json", "out/alias.json", "--sign", "--", "--bundle", str(alias), *sign]
    expect_failure(publish("charts", *target, *aliased), "one summary and signature file", "must name different files")
    check(not alias.exists(), "a run with one path signed")
    check(registry.since(mark) == [], f"refused or failed signing contacted the registry: {registry.since(mark)}")
    check(not (OPERATOR / "out" / "refused.sigstore.json").exists(), "the refused run signed")
    names = registry.repository_names()
    result = publish("charts", *signed, "--bundle", "out/signed.sigstore.json", *sign)
    succeeds(result, "signing and publishing //:charts_bundle")
    signer.check_signed("out/signed.sigstore.json", CHARTS.statement, CHARTS.root_blob)
    check(not CHARTS.images, "//:charts_bundle has an image")
    check(
        registry.repository_names() - names == {"chartsonly/bundle"} | {c["annotations"][TITLE] for c in CHARTS.charts},
        f"the chart-only bundle pushed an image: {sorted(registry.repository_names() - names)}",
    )
    for child in CHARTS.charts:
        reference = child["annotations"][TITLE]
        pushed = registry.tag(reference, tag(child["annotations"][VERSION]))
        check(pushed == child["digest"], f"{registry.host}/{reference} is not the chart child")
    (bundle_tag,) = {tag(c["annotations"][VERSION]) + "-charts" for c in CHARTS.charts}
    check(registry.tag("chartsonly/bundle", bundle_tag) == CHARTS.digest, "the bundle root is not the .digest digest")
    summary = json.loads((OPERATOR / "out" / "signed.json").read_bytes())
    check(summary["image"] is None and summary["root"] == CHARTS.digest, f"summary: {summary}")
    check(
        summary["bundle"]
        == {"reference": f"{bundle_repository}:{bundle_tag}", "digest": CHARTS.digest, "status": "pushed"},
        f"summary bundle: {summary['bundle']}",
    )
    check(summary["signature"] == "out/signed.sigstore.json", f"summary signature: {summary['signature']}")

    # Cosign exits 0 under --help without writing; the old signature file is refused.
    before, mark = (OPERATOR / "out" / "signed.sigstore.json").read_bytes(), registry.mark()
    result = publish("charts", *signed, "--bundle", "out/signed.sigstore.json", *sign, "--help")
    expect_failure(result, "a Cosign run that writes no bundle", "did not write out/signed.sigstore.json")
    check(registry.since(mark) == [], f"the unsigned run contacted the registry: {registry.since(mark)}")
    after = (OPERATOR / "out" / "signed.sigstore.json").read_bytes()
    check(after == before, "the unsigned run changed the signature file")


if __name__ == "__main__":
    main()
