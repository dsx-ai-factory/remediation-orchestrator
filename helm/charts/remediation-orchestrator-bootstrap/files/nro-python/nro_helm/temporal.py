# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Implement Temporal readiness and bootstrap prerequisites through its CLI.

Deployment commands probe the frontend or namespace, then verify or manage the
namespace and required Keyword search attributes according to configured modes.
Shared authentication and bounded command handling keep these operations
consistent, while reconciliation verifies postconditions after creation attempts.
"""

import json
import os
import sys
import time

from .cli import TaskError, positive
from .process import emit, pause, run

ATTRIBUTES = ("CreatedBy", "ScriptWorkflowName", "Hostname", "ClusterID", "TenantUUID")
KEYWORD = ("Keyword", "INDEXED_VALUE_TYPE_KEYWORD")


def cli_arguments(arguments: list[str]) -> list[str]:
    env = os.environ
    auth = env["AUTH_MODE"]
    if auth == "none":
        flags = ["--tls=false"]
    elif auth == "apiKey":
        # TEMPORAL_API_KEY is consumed by the CLI, never copied into argv.
        flags = ["--tls"]
    elif auth == "mtls":
        flags = ["--tls", "--tls-cert-path", "/temporal-tls/client.crt", "--tls-key-path", "/temporal-tls/client.key"]
        if env.get("TLS_CA_KEY"):
            flags += ["--tls-ca-path", "/temporal-tls/ca.crt"]
        if env.get("TLS_SERVER_NAME"):
            flags += ["--tls-server-name", env["TLS_SERVER_NAME"]]
    else:
        raise TaskError("Unsupported authentication mode")
    connection = [
        "--disable-config-file",
        "--address",
        env["TEMPORAL_ADDRESS"],
        "--namespace",
        env["TEMPORAL_NAMESPACE"],
    ]
    timeout = env["COMMAND_TIMEOUT"]
    output = ["--output", "json", "--color", "never", "--command-timeout", timeout, "--client-connect-timeout", timeout]
    return ["temporal", *flags, *connection, *output, *arguments]


def command(arguments: list[str], *, deadline: float = float("inf"), errors: bool = True):
    timeout = os.environ["COMMAND_TIMEOUT"]
    if not timeout.endswith("s"):
        raise TaskError("COMMAND_TIMEOUT must be a positive duration in seconds")
    seconds = positive(timeout[:-1])
    # CLI 1.6.2 puts the connect timeout under the command context deadline.
    # Allow process startup and CLI error reporting a small additional margin.
    result = run(cli_arguments(arguments), deadline=min(deadline, time.monotonic() + seconds + 2))
    if result.returncode == 124:
        result.stderr = (
            f"Temporal CLI did not finish within its supervision deadline (command timeout {timeout})\n".encode()
        )
    if errors:
        emit(result.stderr, error=True)
    return result


def document(data: bytes, message: str):
    try:
        return json.loads(data)
    except (ValueError, UnicodeDecodeError):
        raise TaskError(message) from None


def namespace_valid(data: bytes, namespace: str) -> bool:
    try:
        value = json.loads(data)
    except (ValueError, UnicodeDecodeError):
        return False
    if not isinstance(value, dict) or not isinstance(value.get("namespaceInfo"), dict):
        return False
    info = value["namespaceInfo"]
    return info.get("name") == namespace and info.get("state") in ("Registered", "NAMESPACE_STATE_REGISTERED")


def namespace_names(data: bytes) -> list[str]:
    message = "Malformed namespace list JSON"
    value = document(data, message)
    if not isinstance(value, list):
        raise TaskError(message)
    names = []
    for item in value:
        if (
            not isinstance(item, dict)
            or not isinstance(item.get("namespaceInfo"), dict)
            or not isinstance(item["namespaceInfo"].get("name"), str)
        ):
            raise TaskError(message)
        names.append(item["namespaceInfo"]["name"])
    return names


def attributes_document(data: bytes) -> dict:
    message = "Malformed search-attribute JSON"
    value = document(data, message)
    if not isinstance(value, dict) or not any(
        key in value for key in ("customAttributes", "systemAttributes", "storageSchema")
    ):
        raise TaskError(message)
    for key in ("customAttributes", "systemAttributes"):
        if key in value and (
            not isinstance(value[key], dict) or not all(isinstance(item, str) for item in value[key].values())
        ):
            raise TaskError(message)
    return value


def attribute_type(value: dict, name: str) -> str:
    custom_attributes = value.get("customAttributes", {})
    system_attributes = value.get("systemAttributes", {})
    # A custom attribute shadows a system one. Test membership rather than
    # truthiness so an empty type string is reported, not skipped.
    if name in custom_attributes:
        return custom_attributes[name]
    return system_attributes.get(name, "missing")


def check_type(value: dict, name: str) -> str:
    kind = attribute_type(value, name)
    if kind not in KEYWORD + ("missing",):
        raise TaskError(f"Search attribute {name} has wrong type {kind}; expected Keyword")
    return kind


def wait(args: list[str]) -> int:
    if args:
        return 2
    env = os.environ
    # Report an unsupported auth mode before parsing the timing settings.
    cli_arguments([])
    timeout = positive(env["READINESS_TIMEOUT_SECONDS"])
    interval = positive(env["READINESS_INTERVAL_SECONDS"])
    if env["NAMESPACE_MODE"] == "manage":
        probe = ["operator", "cluster", "health"]
        target = f"Temporal frontend at {env['TEMPORAL_ADDRESS']}"
    else:
        probe = ["operator", "namespace", "describe"]
        target = f"Temporal namespace {env['TEMPORAL_NAMESPACE']} at {env['TEMPORAL_ADDRESS']}"
    deadline = time.monotonic() + timeout
    last_errors = b""
    while time.monotonic() < deadline:
        result = command(probe, deadline=deadline, errors=False)
        if result.returncode == 0:
            print(f"{target} is ready")
            return 0
        last_errors = result.stderr
        if time.monotonic() < deadline:
            print(f"Waiting for {target}", flush=True)
            pause(interval, deadline)
    print(f"{target} was not ready within {timeout}s", file=sys.stderr)
    # Show only the last few lines of the final probe's errors.
    error_tail = b"\n".join(last_errors.splitlines()[-3:])
    if last_errors:
        error_tail += b"\n"
    emit(error_tail, error=True)
    return 1


def prerequisites(args: list[str]) -> int:
    if args:
        return 2
    env = os.environ
    namespace = env["TEMPORAL_NAMESPACE"]
    attempts = positive(env["RETRY_ATTEMPTS"])
    delay = int(env["RETRY_DELAY_SECONDS"])
    if delay < 0:
        raise TaskError("RETRY_DELAY_SECONDS must be nonnegative")

    def retry_pause():
        # Retries are bounded by attempt count, not by a wall-clock deadline.
        pause(delay, float("inf"))

    # mode is the remaining-action state for this run, starting from the
    # configured setting. After one creation attempt it drops to "verify" so
    # later attempts only describe the namespace and never create it again.
    mode = env["NAMESPACE_MODE"]
    hint = (
        "check the CLI errors above, temporal.address and the Temporal credentials"
        if mode == "manage"
        else "check the CLI errors above; verify mode never creates the namespace, so create it, or set temporal.management: manage in the Helmfile state (temporal.namespaceManagement.mode: manage with plain Helm)"
    )
    attempt = 1
    while True:
        result = command(["operator", "namespace", "describe"])
        if result.returncode == 0:
            if not namespace_valid(result.stdout, namespace):
                raise TaskError("Malformed namespace JSON, wrong namespace, or namespace is not registered")
            break
        if mode == "manage":
            # Create only after a successful list proves the namespace absent. A
            # failed list or a failed describe of a listed namespace is not
            # evidence of absence, so those cases retry read-only checks.
            listed = command(["operator", "namespace", "list"])
            if listed.returncode == 0:
                if namespace not in namespace_names(listed.stdout):
                    created = command(["operator", "namespace", "create", "--retention", env["NAMESPACE_RETENTION"]])
                    emit(created.stdout)
                    if created.returncode:
                        print("Namespace creation failed; checking the postcondition", file=sys.stderr)
                    mode = "verify"
                    hint = "creation was attempted but no later describe confirmed it; check the CLI errors above and the Temporal credentials"
                    # A creation on the last discovery attempt still gets a full
                    # verification budget, including simultaneous creators.
                    attempt = 0
                else:
                    print("Namespace exists but could not be described; retrying read-only checks", file=sys.stderr)
            else:
                print("Cannot discover namespaces; retrying read-only checks without creation", file=sys.stderr)
        if attempt >= attempts:
            raise TaskError(
                f"Temporal namespace {namespace} at {env['TEMPORAL_ADDRESS']} could not be described after {attempts} attempts (temporal.retry.attempts); {hint}"
            )
        attempt += 1
        retry_pause()

    def read_attributes(expected_name=None):
        for retry in range(attempts):
            if retry:
                retry_pause()
            listed = command(["operator", "search-attribute", "list"])
            if listed.returncode:
                continue
            current = attributes_document(listed.stdout)
            if expected_name is None or check_type(current, expected_name) in KEYWORD:
                return current
        if expected_name is None:
            raise TaskError("Cannot list search attributes within the retry bound")
        raise TaskError(f"Creation of {expected_name} did not establish a Keyword attribute")

    attributes = read_attributes()
    # Preflight *all* existing types before any mutation.
    for name in ATTRIBUTES:
        check_type(attributes, name)
    for name in ATTRIBUTES:
        if check_type(attributes, name) in KEYWORD:
            continue
        if env["ATTRIBUTES_MODE"] != "manage":
            raise TaskError(f"Required Keyword search attribute {name} is missing; provision it or select manage mode")
        created = command(["operator", "search-attribute", "create", "--name", name, "--type", "Keyword"])
        emit(created.stdout)
        if created.returncode:
            print(f"Creation of {name} failed; checking the typed postcondition", file=sys.stderr)
        attributes = read_attributes(expected_name=name)
    print("Temporal namespace and all five Keyword search attributes verified")
    return 0
