# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Checks, runfiles lookup, operator environments and offline Cosign shared by the integration tests."""

import base64
import json
import os
from pathlib import Path
import re
import subprocess
import sys

from python.runfiles import runfiles

RUNFILES = runfiles.Create()
RUNFILES_DIR = Path(os.environ.get("RUNFILES_DIR") or os.environ["TEST_SRCDIR"])
DSSE_TYPE = "application/vnd.in-toto+json"


def fail(message):
    print(f"FAIL: {message}", file=sys.stderr)
    sys.exit(1)


def check(condition, message):
    if not condition:
        fail(message)


def location(name):
    path = RUNFILES.Rlocation(name)
    if not path or not Path(path).exists():
        fail(f"runfile not found: {name}")
    return Path(path)


def succeeds(result, what):
    check(result.returncode == 0, f"{what} failed:\n{result.stdout}{result.stderr}")
    return result.stdout


def run(command, *, env, cwd=None):
    """Runs a launcher or tool quietly, without stdin; the result is returned unchecked."""
    return subprocess.run(
        [str(a) for a in command], env=env, cwd=cwd, capture_output=True, text=True, stdin=subprocess.DEVNULL
    )


def expect_failure(result, what, *diagnostics):
    """The run failed and its combined output holds every diagnostic; returns the output."""
    output = result.stdout + result.stderr
    check(result.returncode != 0, f"{what} succeeded:\n{output}")
    for diagnostic in diagnostics:
        check(diagnostic in output, f"{what}: expected {diagnostic!r}, got:\n{output}")
    return output


def operator_env(home):
    """An operator's environment for a generated launcher or a pinned tool.

    The caller's environment without Bazel's runfiles and working directory, proxies,
    and Cosign and Helm settings, with isolated homes under home and an empty key
    password for the throwaway signing key.
    """
    return {
        key: value
        for key, value in os.environ.items()
        if not key.startswith(("RUNFILES_", "COSIGN_", "HELM_"))
        and key not in ("JAVA_RUNFILES", "TEST_SRCDIR", "BUILD_WORKING_DIRECTORY")
        and not key.lower().endswith("_proxy")
    } | {
        "HOME": str(home),
        "DOCKER_CONFIG": str(home / "docker"),
        "HELM_CACHE_HOME": str(home / "cache"),
        "HELM_CONFIG_HOME": str(home / "config"),
        "HELM_DATA_HOME": str(home / "data"),
        "KUBECONFIG": str(home / "kubeconfig"),
        "COSIGN_PASSWORD": "",
    }


def default_outputs(var):
    """The runfile names of an OCI target's layout, digest file and provenance statement.

    var holds the target's $(rlocationpaths). A chart OCI target has no statement: None.
    """
    names = os.environ[var].split()
    layouts = [n for n in names if not n.endswith((".digest", ".provenance.json"))]
    digests = [n for n in names if n.endswith(".digest")]
    statements = [n for n in names if n.endswith(".provenance.json")]
    check(len(layouts) == 1 and len(digests) == 1, f"{var} must name one layout and one digest file")
    check(len(statements) <= 1, f"{var} must name at most one provenance statement")
    return layouts[0], digests[0], statements[0] if statements else None


def bundle_outputs(var):
    """default_outputs of an nro_oci_bundle, which always has a provenance statement."""
    layout, digest, statement = default_outputs(var)
    check(statement, f"{var}: the default outputs do not include one provenance statement")
    return layout, digest, statement


def layout_inputs(var):
    """The layout directory and digest file among an OCI target's default outputs.

    A bundle's default outputs also hold its provenance statement, which this skips. A
    sandbox may stage a tree artifact in the runfiles as a link per file, so the layout
    is the directory holding the real oci-layout file: the action's output tree, whose
    blobs must be regular files.
    """
    layout, digest, _ = default_outputs(var)
    return (location(layout) / "oci-layout").resolve(strict=True).parent, location(digest)


def env_layout(var):
    """The layout directory and root digest of an OCI target."""
    layout, digest_file = layout_inputs(var)
    text = digest_file.read_text()
    check(re.fullmatch(r"sha256:[0-9a-f]{64}\n", text) is not None, f"{var}: invalid digest file {text!r}")
    return layout, text.strip()


def statement_path(var):
    """The provenance statement among a bundle's default outputs."""
    return location(bundle_outputs(var)[2])


def blob_path(layout, digest):
    """The blob of a sha256:<hex> digest in an OCI image layout."""
    return layout / "blobs" / "sha256" / digest.removeprefix("sha256:")


def blob(layout, digest):
    return blob_path(layout, digest).read_bytes()


class OfflineCosign:
    """The pinned Cosign, run offline in an operator's directory.

    It signs with a throwaway key pair under keys/ and a service-free signing
    configuration in cwd, and verifies with the public key and --insecure-ignore-tlog,
    the policy for a local key without a transparency log. No transparency log or trust
    root is contacted.
    """

    def __init__(self, executable, *, cwd, env):
        self.executable = executable
        self.cwd = Path(cwd)
        self.env = env

    def prepare(self):
        """Creates the key pair and signing configuration; returns the signing arguments."""
        generated = run(
            [self.executable, "generate-key-pair", "--output-key-prefix", "keys/signer"], env=self.env, cwd=self.cwd
        )
        succeeds(generated, "generating the signing key")
        created = run(
            [self.executable, "signing-config", "create", "--out", "offline-signing-config.json"],
            env=self.env,
            cwd=self.cwd,
        )
        succeeds(created, "signing-config create")
        return ["--key", "keys/signer.key", "--signing-config", "offline-signing-config.json"]

    def verify(self, bundle, blob):
        """Natively verifies a Sigstore bundle for blob with the throwaway key; the result is unchecked."""
        command = [self.executable, "verify-blob-attestation", "--bundle", bundle, "--key", "keys/signer.pub"]
        command += ["--type", "slsaprovenance1", "--insecure-ignore-tlog", blob]
        return run(command, env=self.env, cwd=self.cwd)

    def check_signed(self, bundle, statement, blob):
        """The Sigstore bundle's DSSE payload is the unchanged statement and verifies for the blob."""
        envelope = json.loads((self.cwd / bundle).read_bytes())["dsseEnvelope"]
        check(envelope["payloadType"] == DSSE_TYPE, f"{bundle}: payload type {envelope['payloadType']}")
        payload = base64.b64decode(envelope["payload"])
        check(payload == Path(statement).read_bytes(), f"{bundle} does not sign the statement")
        succeeds(self.verify(bundle, blob), f"verifying {bundle}")
