#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Emulate Helm, kubectl and Temporal for offline bootstrap and readiness tests.

The test harness copies this script under each tool's name, and argv[0] selects
the command behavior without invoking the real tool or contacting a service.
Environment-selected fixtures model credentials, readiness failures and database
failover; MOCK_RESPONSES scripts Temporal answers, MOCK_STATE records Temporal
calls and GATE_JSON_TRACE records the other tool calls.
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


# Fake tool behavior for offline bootstrap and gate tests.
# Each copied executable selects its tool from argv[0].


def _output(text, code=0):
    sys.stdout.write(text + "\n")
    return code


def _error(text="", code=1):
    sys.stderr.write(text + "\n")
    return code


def _temporal(args):
    """Answer from the MOCK_RESPONSES script and append the call to MOCK_STATE.

    Each subcommand (the two words after "operator") takes its next scripted
    response, and the last one repeats. Tests assert on the recorded argv and
    TEMPORAL_* environment instead of the fake checking them here."""
    if "operator" not in args:
        return _error("unexpected Temporal command", 9)
    command = " ".join(args[args.index("operator") + 1 :][:2])
    responses = json.loads(Path(os.environ["MOCK_RESPONSES"]).read_text()).get(command)
    if not responses:
        return _error("unexpected Temporal command", 9)
    path = Path(os.environ["MOCK_STATE"])
    state = json.loads(path.read_text()) if path.exists() else {"calls": []}
    index = sum(call["command"] == command for call in state["calls"])
    environment = {key: value for key, value in os.environ.items() if key.startswith("TEMPORAL_")}
    state["calls"].append({"command": command, "argv": args, "env": environment})
    path.write_text(json.dumps(state))
    response = responses[min(index, len(responses) - 1)]
    time.sleep(response.get("delay", 0))
    if response["rc"] == 0:
        return _output(response["out"])
    return _error(response["out"], response["rc"])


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
        if args[:2] == ["plugin", "list"]:
            return _output("NAME\tVERSION\tDESCRIPTION\ndiff\t3.14.0\tPreview helm upgrade changes as a diff")
        if "list" in args:
            return _output("[]")
        if "status" in args:
            return _output('{"info":{"status":"deployed"}}')
        return 0
    return _error("unexpected fake executable: " + tool, 9)


if __name__ == "__main__":
    sys.exit(main(Path(sys.argv[0]).name, sys.argv[1:]))
