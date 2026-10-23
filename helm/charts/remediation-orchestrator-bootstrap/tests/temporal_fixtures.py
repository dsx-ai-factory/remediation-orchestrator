# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Run bootstrap Python tasks against a stateful fake Temporal CLI.

Reconciliation and mounted-code cases use these helpers to seed service state,
override task settings and inspect recorded calls without a live Temporal server.
The same harness accepts native or projected-volume entrypoints so both execute
with the same fake CLI setup.
"""

from types import SimpleNamespace
import json
import os
import sys
from nrotest.helpers import check, command, install_fake, read_text, temp_dir, test_env, write_text
from bootstrap_fixtures import root


REQUIRED = ["CreatedBy", "ScriptWorkflowName", "Hostname", "ClusterID", "TenantUUID"]
BASE_ENV = {
    "TEMPORAL_ADDRESS": "test:7233",
    "TEMPORAL_NAMESPACE": "remediation-orchestrator",
    "AUTH_MODE": "none",
    "NAMESPACE_MODE": "verify",
    "COMMAND_TIMEOUT": "5s",
}


def execute(task, state, settings, good, timeout, entry=None):
    """Run task with the fake temporal CLI first on PATH; settings override BASE_ENV.

    The default state file starts as {}; a non-None state is then written to the
    selected MOCK_STATE, which settings may override."""
    env = test_env()
    directory = temp_dir(prefix="bootstrap fixture ")
    env["PATH"] = directory + os.pathsep + env["PATH"]
    env["MOCK_STATE"] = directory + "/state.json"
    install_fake(directory, "temporal")
    # Order matters: seed the default file, let settings replace MOCK_STATE,
    # then write any supplied state to whichever path is now selected.
    write_text(env["MOCK_STATE"], "{}")
    env |= BASE_ENV | settings
    if state is not None:
        write_text(env["MOCK_STATE"], json.dumps(state))
    result = command([sys.executable, "-I", "-B", entry or root() + "/scripts", task], env=env, timeout=timeout)
    check.eq(result.returncode == 0, good, "unexpected task outcome: \n" + result.stdout + result.stderr)
    return SimpleNamespace(result=result, final=json.loads(read_text(env["MOCK_STATE"])))


def valid_state():
    return {"namespace": True, "attributes": {name: "Keyword" for name in REQUIRED}}


def run_script(state, good=True, extra=None, entry=None):
    settings = {
        "TLS_CA_KEY": "ca.pem",
        "TLS_SERVER_NAME": "test.example",
        "NAMESPACE_RETENTION": "72h",
        "ATTRIBUTES_MODE": "verify",
        "RETRY_ATTEMPTS": "2",
        "RETRY_DELAY_SECONDS": "0",
    }
    # These cases inspect responses and call counts, not command deadlines. Leave
    # room for fake process startup when independent consumer suites run together.
    return execute("temporal-prerequisites", state, settings | (extra or {}), good, 60, entry)


def no_create(outcome):
    for call in outcome.final.get("calls", []):
        check.false("create" in call)


def count_call(outcome, command, count):
    """Check how many recorded calls start with the command prefix."""
    matching_calls = [call for call in outcome.final.get("calls", []) if call[: len(command)] == command]
    check.eq(len(matching_calls), count)


def run_wait(failures=0, good=True, extra=None, watchdog=60, entry=None):
    settings = {
        "MOCK_WAIT": "1",
        "MOCK_FAILURES": str(failures),
        "READINESS_TIMEOUT_SECONDS": "30",
        "READINESS_INTERVAL_SECONDS": "1",
        "TLS_CA_KEY": "",
        "TLS_SERVER_NAME": "",
    }
    return execute("wait-temporal", None, settings | (extra or {}), good, watchdog, entry)
