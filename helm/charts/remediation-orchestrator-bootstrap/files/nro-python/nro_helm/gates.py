# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Implement read-only CNPG operator and PostgreSQL presync readiness gates.

Helmfile invokes these deployment commands to check admission readiness and
authenticated SQL before dependent releases proceed, using its inherited
KUBECONFIG. Each gate shares one deadline across its probes and retries.
"""

import base64
import binascii
import sys
import time

from .cli import TaskError, positive
from .process import emit, pause, run

DEFAULT_TIMEOUT = "900"


def optional(args: list[str], index: int, default: str = "") -> str:
    """Return an optional positional argument; an empty one means the default."""
    return args[index] if len(args) > index and args[index] else default


def gate_timeout(value: str) -> int:
    """Return positive seconds, or 0 so the caller reports its usage error."""
    try:
        return positive(value or DEFAULT_TIMEOUT)
    except TaskError:
        return 0


def readiness_limit(timeout: int) -> str:
    return f"the {timeout}s readiness deadline (readiness.timeoutSeconds)"


def kubectl(context: str, deadline: float, *prefix: str):
    """Bind the kube context, leading arguments and gate deadline to every kubectl call."""
    command = ["kubectl", "--request-timeout=10s"]
    if context:
        command += ["--context", context]
    command += prefix

    def call(*arguments: str, input: bytes | None = None):
        # Resolve the module-level run on each call so tests can patch gates.run.
        return run(command + list(arguments), deadline=deadline, input=input)

    return call


def operator(args: list[str]) -> int:
    if not 2 <= len(args) <= 5:
        print(
            "usage: wait-for-cnpg-operator OPERATOR_NAMESPACE DEPLOYMENT [TIMEOUT_SECONDS] [EXPECTED_IMAGE] [KUBE_CONTEXT]",
            file=sys.stderr,
        )
        return 2
    namespace, deployment = args[:2]
    timeout = gate_timeout(optional(args, 2))
    if not all(args[:2]) or not timeout:
        print("namespace, deployment and positive timeout required", file=sys.stderr)
        return 2
    expected_image = optional(args, 3, "ghcr.io/cloudnative-pg/cloudnative-pg:1.30.1")
    # One deadline covers every step below, so readiness.timeoutSeconds bounds
    # the whole gate rather than each kubectl call.
    deadline = time.monotonic() + timeout
    kubectl_run = kubectl(optional(args, 4), deadline)
    limit = readiness_limit(timeout)

    def slow(description):
        return TaskError(
            f"CNPG operator gate: {description} failed or did not finish within {limit}; raise readiness.timeoutSeconds only if the operator is just slow"
        )

    def step(description, *arguments):
        remaining_seconds = max(0, deadline - time.monotonic())
        result = kubectl_run(*arguments, f"--timeout={remaining_seconds:.3f}s")
        emit(result.stdout)
        emit(result.stderr, error=True)
        if result.returncode:
            raise slow(description)

    for resource in ("clusters", "databases", "backups", "scheduledbackups", "poolers"):
        crd = f"{resource}.postgresql.cnpg.io"
        step(f"CRD {crd} becoming Established", "wait", "--for=condition=Established", f"crd/{crd}")
    target = f"deployment/{deployment}"
    step(f"the rollout of Deployment {namespace}/{deployment}", "-n", namespace, "rollout", "status", target)
    # Unlike the steps above, the image read does not echo kubectl output.
    image = "jsonpath={.spec.template.spec.containers[0].image}"
    result = kubectl_run("-n", namespace, "get", target, "-o", image)
    if result.returncode:
        raise slow(f"reading the image of Deployment {namespace}/{deployment}")
    actual_image = result.stdout.decode(errors="replace").rstrip("\n")
    if actual_image != expected_image:
        raise TaskError(
            f"CNPG operator image mismatch in Deployment {namespace}/{deployment}: found {actual_image or '<none>'}, expected {expected_image}; change cnpg.expectedImage only after validating that operator version"
        )
    addresses = "jsonpath={.subsets[*].addresses[*].ip}"
    endpoints = ["-n", namespace, "get", "endpoints", "cnpg-webhook-service", "-o", addresses]
    checks = [(endpoints, f"a ready endpoint of Service {namespace}/cnpg-webhook-service")]
    ca_bundle = "jsonpath={.webhooks[*].clientConfig.caBundle}"
    for flavor in ("mutating", "validating"):
        kind, name = f"{flavor}webhookconfiguration", f"cnpg-{flavor}-webhook-configuration"
        checks.append((["get", kind, name, "-o", ca_bundle], f"a CA bundle in {kind} {name}"))
    missing = [description for _, description in checks]
    while time.monotonic() < deadline:
        missing = []
        for arguments, description in checks:
            result = kubectl_run(*arguments)
            if result.returncode or not result.stdout.strip():
                missing.append(description)
        if not missing:
            print(f"CNPG operator and admission webhook ready ({namespace}/{deployment})")
            return 0
        pause(2, deadline)
    raise TaskError(f"CNPG admission webhook was not ready within {limit}; missing: {'; '.join(missing)}")


def conninfo_quote(value: str) -> str:
    """Quote a libpq keyword value without interpreting a URI or shell syntax."""
    if "\0" in value:
        raise TaskError("PostgreSQL connection fields cannot contain NUL")
    return "'" + value.replace("\\", "\\\\").replace("'", "\\'") + "'"


def password_input(password: bytes) -> bytes:
    if not password or any(character in password for character in (b"\r", b"\n", b"\0")):
        raise TaskError("password must be nonempty and cannot contain CR, LF or NUL")
    return password + b"\n"


def postgresql(args: list[str]) -> int:
    if not 5 <= len(args) <= 8:
        print(
            "usage: wait-for-postgresql NAMESPACE CLUSTER SECRET DATABASE OWNER [TIMEOUT_SECONDS] [ADDITIONAL_DATABASE] [KUBE_CONTEXT]",
            file=sys.stderr,
        )
        return 2
    namespace, cluster, secret, database, owner = args[:5]
    timeout = gate_timeout(optional(args, 5))
    if not all(args[:5]) or not timeout:
        print("namespace, resource names and positive timeout required", file=sys.stderr)
        return 2
    additional_database = optional(args, 6)
    # One deadline covers the Cluster wait, the Secret read and the SQL checks
    # for both databases; a later database gets only the time that remains.
    deadline = time.monotonic() + timeout
    kubectl_run = kubectl(optional(args, 7), deadline, "-n", namespace)
    limit = readiness_limit(timeout)
    resource = f"cluster.postgresql.cnpg.io/{cluster}"
    result = kubectl_run("wait", "--for=condition=Ready", resource, f"--timeout={timeout}s")
    if result.returncode:
        raise TaskError(
            f"PostgreSQL gate: CNPG Cluster {namespace}/{cluster} did not become Ready within {limit}; check kubectl describe cluster.postgresql.cnpg.io/{cluster}, and raise readiness.timeoutSeconds only if it is just slow"
        )
    credentials = 'jsonpath={.data.uri}{"\\n"}{.data.username}{"\\n"}{.data.password}{"\\n"}'
    result = kubectl_run("get", "secret", secret, "-o", credentials)
    try:
        fields = result.stdout.splitlines()
        if result.returncode or len(fields) != 3 or not all(fields):
            raise ValueError()
        uri, username, password = (base64.b64decode(field, validate=True) for field in fields)
        if not uri or not username or not password:
            raise ValueError()
    except (ValueError, binascii.Error):
        raise TaskError(
            f"PostgreSQL gate: Secret {namespace}/{secret} needs base64 keys uri, username and password (CNPG writes it for Cluster {cluster}); check that it exists and holds all three"
        ) from None
    if username != owner.encode():
        raise TaskError(
            f"PostgreSQL gate: Secret {namespace}/{secret} has a username other than the expected database owner {owner} (Cluster {cluster}); the Secret must be the owner's CNPG application Secret"
        )
    try:
        stdin = password_input(password)
    except TaskError as error:
        raise TaskError(f"PostgreSQL gate: Secret {namespace}/{secret} {error}") from None
    for target_database in [database] + ([additional_database] if additional_database else []):
        primary = ""
        last_error = "no attempt ran before the deadline"
        conninfo = " ".join(
            f"{key}={conninfo_quote(value)}"
            for key, value in {
                "host": f"{cluster}-rw",
                "user": owner,
                "dbname": target_database,
                "connect_timeout": "5",
                "options": "-c statement_timeout=5000",
            }.items()
        )
        psql = ["psql", "-W", "-X", "-At", "-v", "ON_ERROR_STOP=1", "--dbname", conninfo, "-c", "SELECT 1"]
        while time.monotonic() < deadline:
            result = kubectl_run("get", resource, "-o", "jsonpath={.status.currentPrimary}")
            if result.returncode == 124:
                # A lookup at the deadline says nothing about the primary. Keep
                # the last SQL attempt's target and diagnostic for the failure.
                pause(2, deadline)
                continue
            primary = result.stdout.decode(errors="replace").strip() if result.returncode == 0 else ""
            if not primary:
                last_error = f"CNPG Cluster {namespace}/{cluster} is Ready but records no status.currentPrimary; check kubectl describe cluster.postgresql.cnpg.io/{cluster}"
            else:
                # psql's forced password prompt reads stdin without a TTY. Never
                # pass the password in argv, env, shell source or a scratch file.
                result = kubectl_run("exec", "-i", primary, "-c", "postgres", "--", *psql, input=stdin)
                if result.returncode == 0 and result.stdout.rstrip(b"\n") == b"1":
                    print(f"PostgreSQL authenticated SQL ready ({namespace}/{cluster}, database {target_database})")
                    break
                # Avoid reflecting server or credential-helper output that may
                # contain connection credentials.
                last_error = (
                    "authenticated SELECT 1 command did not finish before the deadline"
                    if result.returncode == 124
                    else "authenticated SELECT 1 failed or returned an unexpected result"
                )
            pause(2, deadline)
        else:
            raise TaskError(
                f"PostgreSQL gate: SELECT 1 as {owner} on database {target_database} through Service {namespace}/{cluster}-rw (run in pod {primary or '<none>'}) did not succeed within {limit}; last error: {last_error}"
            )
    return 0
