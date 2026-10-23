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

"""Emulate Helm, kubectl and Temporal for offline bootstrap and readiness tests.

The test harness copies this script under each tool's name, and argv[0] selects
the command behavior without invoking the real tool or contacting a service.
Environment-selected fixtures model credentials, readiness failures and database
failover; MOCK_STATE persists Temporal state and GATE_JSON_TRACE records tool calls.
Heartbeat children and silent failures let tests exercise subprocess deadlines
and descendant cleanup through the same executable.
"""

import base64
import json
import os
from pathlib import Path
import sys
import subprocess
import time


def b64(value):
    return base64.b64encode(value.encode()).decode()


# Stateful fake tool behavior for offline bootstrap and gate tests.
# Each copied executable selects its tool from argv[0].


def _value(args, name, default=""):
    return args[args.index(name) + 1] if name in args else default


def _write(state):
    path = os.environ.get("MOCK_STATE", "")
    if path:
        Path(path).write_text(json.dumps(state))


def _output(text, code=0):
    sys.stdout.write(text + "\n")
    return code


def _error(text="", code=1):
    sys.stderr.write(text + "\n")
    return code


def _temporal(args):
    for flag, expected in [("--address", "test:7233"), ("--namespace", "remediation-orchestrator")]:
        if _value(args, flag) != expected:
            return _error("mock assertion failed: " + flag, 9)
    if "--disable-config-file" not in args or "secret-token" in args:
        return _error("mock assertion failed: config/credential transport", 9)
    auth = os.environ.get("AUTH_MODE", "none")
    if auth == "apiKey" and (os.environ.get("TEMPORAL_API_KEY", "") != "secret-token" or "--tls" not in args):
        return _error("mock assertion failed: API key transport", 9)
    if auth == "mtls":
        for flag, expected in [
            ("--tls-cert-path", "/temporal-tls/client.crt"),
            ("--tls-key-path", "/temporal-tls/client.key"),
            ("--tls-ca-path", "/temporal-tls/ca.crt"),
            ("--tls-server-name", os.environ.get("TLS_SERVER_NAME", "")),
        ]:
            if _value(args, flag) != expected:
                return _error("mock assertion failed: " + flag, 9)
    if auth == "none" and "--tls=false" not in args:
        return _error("mock assertion failed: --tls=false", 9)
    command = args[args.index("operator") + 1 :]
    path = os.environ.get("MOCK_STATE", "")
    state = json.loads(Path(path).read_text())
    state.setdefault("calls", []).append(command)
    state.setdefault("argv", []).append(args)
    if os.environ.get("MOCK_WAIT", ""):
        _write(state)
        if len(state["calls"]) <= int(os.environ.get("MOCK_FAILURES", "0")):
            return _error("connection refused")
        return _output("{}")
    for flag, expected in [("--output", "json"), ("--command-timeout", os.environ.get("COMMAND_TIMEOUT", ""))]:
        if _value(args, flag) != expected:
            return _error("mock assertion failed: " + flag, 9)
    kind = " ".join(command[:2])
    response = ""
    code = 0
    if kind == "namespace describe":
        # transient_failures models lost connectivity: the describe fails and
        # the following list fails too, so discovery cannot claim absence.
        # transient_describe_failures fails only the describe; the list still
        # shows an existing namespace, which must not be treated as absent.
        if state.get("transient_failures", 0):
            state["transient_failures"] -= 1
            state["readiness_blocked"] = True
            code = 1
        else:
            state["readiness_blocked"] = False
            if state.get("transient_describe_failures", 0):
                state["transient_describe_failures"] -= 1
                code = 1
            elif state.get("auth_error") or not state.get("namespace"):
                code = 1
            else:
                response = state.get(
                    "namespace_response",
                    json.dumps(
                        {
                            "namespaceInfo": {
                                "name": "remediation-orchestrator",
                                "state": state.get("namespace_state", "Registered"),
                            }
                        }
                    ),
                )
    elif kind == "namespace list":
        if state.get("auth_error") or state.get("readiness_blocked"):
            code = 1
        else:
            response = state.get(
                "namespaces_response",
                json.dumps([{"namespaceInfo": {"name": "remediation-orchestrator"}}] if state.get("namespace") else []),
            )
    elif kind == "namespace create":
        if _value(args, "--retention") != "72h":
            return _error("mock assertion failed: --retention", 9)
        if state.get("namespace_create_failure"):
            code = 1
        else:
            state["namespace"] = True
            if state.get("namespace_create_race"):
                code = 1
    elif kind == "search-attribute list":
        response = state.get(
            "malformed", json.dumps({"customAttributes": state.get("attributes", {}), "systemAttributes": {}})
        )
    elif kind == "search-attribute create":
        if _value(args, "--type") != "Keyword" or not _value(args, "--name"):
            return _error("mock assertion failed: attribute create", 9)
        if state.get("create_failure"):
            code = 1
        else:
            state.setdefault("attributes", {})[_value(args, "--name")] = state.get("created_type", "Keyword")
            if state.get("create_race"):
                code = 1
    else:
        return _error("unexpected Temporal command", 9)
    _write(state)
    return _output(response, code)


def _trace(tool, args):
    path = os.environ.get("GATE_JSON_TRACE", "")
    if path:
        record = json.dumps({"tool": tool, "args": args, "contextEnv": os.environ.get("HELM_KUBECONTEXT", "")}) + "\n"
        with open(path, "a") as trace:
            trace.write(record)


def _kubectl(args):
    if (
        os.environ.get("GATE_REQUIRE_HELPER_ENV", "")
        and os.environ.get("CREDENTIAL_HELPER_FIXTURE", "") != "operator-session"
    ):
        return _error("credential helper environment was not inherited", 9)
    _trace("kubectl", args)
    joined = " " + " ".join(args) + " "
    mode = os.environ.get("GATE_MODE", "database")
    if " wait " in joined:
        error = os.environ.get("FAKE_WAIT_ERROR", "")
        cluster = os.environ.get("GATE_FAIL_CLUSTER", "")
        if error or (cluster and "cluster.postgresql.cnpg.io/" + cluster in args):
            return _error(error or "error: timed out waiting for the condition")
    if "get deployment/" in joined:
        if os.environ.get("GATE_IMAGE_DELAY", ""):
            time.sleep(float(os.environ.get("GATE_IMAGE_DELAY", "")))
        return _output(os.environ.get("GATE_CNPG_IMAGE", "ghcr.io/cloudnative-pg/cloudnative-pg:1.30.1"))
    if "get endpoints " in joined:
        return _output("127.0.0.1" if mode == "production" else "")
    if "get mutatingwebhookconfiguration " in joined or "get validatingwebhookconfiguration " in joined:
        return _output("fixture-ca" if mode == "production" else "")
    if "get secret " in joined:
        if mode == "production":
            username = "temporal" if "nro-temporal-db-app" in args else "remediation-orchestrator"
            return _output("\n".join([b64("postgresql://fixture"), b64(username), b64("s3cret")]))
        return _output(
            "\n".join(
                [
                    os.environ.get("FAKE_URI", ""),
                    os.environ.get("FAKE_USERNAME", ""),
                    os.environ.get("FAKE_PASSWORD", ""),
                ]
            )
        )
    if "currentPrimary" in joined:
        # FAKE_NO_PRIMARY wins; otherwise the failover marker moves the primary
        # from db-1 to db-2.
        failover = os.environ.get("FAKE_FAILOVER_DIR", "")
        if os.environ.get("FAKE_NO_PRIMARY", ""):
            primary = ""
        elif failover and os.path.exists(failover + "/removed"):
            primary = "db-2"
        else:
            primary = "db-1"
        return _output(primary)
    if " exec " in joined:
        if "s3cret" in joined:
            return _error("password appeared in arguments", 9)
        if sys.stdin.read().strip() != "s3cret":
            return _error("password not delivered through stdin", 8)
        silent = os.environ.get("FAKE_SILENT_RETRY_DIR", "")
        if silent:
            attempts = Path(silent, "attempts")
            attempts.write_text((attempts.read_text() if attempts.exists() else "") + "exec\n")
            if attempts.read_text().count("\n") > 1:
                return 1
        hanging = os.environ.get("FAKE_HANG_EXEC_DIR", "")
        if hanging:
            return subprocess.call([sys.executable, __file__, "--linger", hanging + "/heartbeat"])
        failover = os.environ.get("FAKE_FAILOVER_DIR", "")
        if failover:
            pod = args[args.index("exec") + 2]
            path = failover + "/targets"
            Path(path).write_text((Path(path).read_text() if os.path.exists(path) else "") + pod + "\n")
            if pod == "db-1":
                Path(failover, "removed").touch()
                return _error('Error from server (NotFound): pods "db-1" not found')
            if pod != "db-2":
                return 7
        if os.environ.get("FAKE_EXEC_ERROR", ""):
            return _error("psql: warming up\n" + os.environ.get("FAKE_EXEC_ERROR", "") + "\n", 2)
        return _output("1")
    if mode == "production" and not any([pattern in joined for pattern in [" wait ", " rollout status ", " exec "]]):
        return _error("unexpected kubectl call", 9)
    return 0


def main(tool, args):
    if args[:1] == ["--linger"]:
        for _ in range(600):
            Path(args[1]).write_text(str(time.monotonic()))
            time.sleep(0.1)
        return 0
    if tool == "temporal":
        return _temporal(args)
    if tool == "kubectl":
        return _kubectl(args)
    if tool == "helm":
        _trace("helm", args)
        if "version" in args:
            return _output("v" + os.environ.get("GATE_HELM_VERSION", "") + "+fixture")
        if "list" in args:
            return _output("[]")
        if "status" in args:
            return _output('{"info":{"status":"deployed"}}')
        return 0
    return _error("unexpected fake executable: " + tool, 9)


if __name__ == "__main__":
    sys.exit(main(Path(sys.argv[0]).name, sys.argv[1:]))
