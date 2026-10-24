# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run files/temporal-prerequisites.sh against scripted Temporal CLI responses.

Loaded by test_bootstrap.py, each ROWS entry becomes one test_script_<name> case.
Every case checks the exact call sequence and the flags, environment and secret
handling of each recorded call, so rows only state what is specific to them.
Rendering of the script into the Job is covered by chart_contracts.py.
"""

from types import SimpleNamespace
import json
import os
import signal
import subprocess
import time
from nrotest.helpers import check, fail, has, lacks
from bootstrap_fixtures import SCRIPT, chart
from temporal_fixtures import (
    ALREADY_EXISTS,
    ATTRIBUTES,
    CONFLICT,
    DESCRIBE,
    FRESH_LIST,
    KEYWORD_LIST,
    REFUSED,
    attribute_list,
    calls,
    describe,
    err,
    healthy,
    ok,
    prepare,
    run_script,
)


CREATE, DESCRIBE_NS, ADD, LIST = (
    "namespace create",
    "namespace describe",
    "search-attribute create",
    "search-attribute list",
)
MANAGE = [CREATE, DESCRIBE_NS, ADD, LIST]
VERIFY = [DESCRIBE_NS, LIST]
SUCCESS = {CREATE: ok(), DESCRIBE_NS: ok(DESCRIBE), ADD: ok(), LIST: ok(KEYWORD_LIST)}
MTLS_ENV = {
    "TEMPORAL_TLS": "true",
    "TEMPORAL_TLS_CLIENT_CERT_PATH": "/temporal-tls/client.crt",
    "TEMPORAL_TLS_CLIENT_KEY_PATH": "/temporal-tls/client.key",
    "TEMPORAL_TLS_SERVER_CA_CERT_PATH": "/temporal-tls/ca.crt",
    "TEMPORAL_TLS_SERVER_NAME": "temporal.example.invalid",
}


def row(name, mode, calls, responses=None, env=None, code=0, contains=(), lacks=(), max_seconds=None, watchdog=60):
    return SimpleNamespace(
        name=name,
        env={"MODE": mode} | (env or {}),
        responses=healthy(responses),
        calls=calls,
        code=code,
        contains=contains,
        lacks=lacks,
        max_seconds=max_seconds,
        watchdog=watchdog,
    )


def timed_out(phase, error):
    return f"Timed out during {phase} for namespace remediation-orchestrator at test:7233; last error:\n{error}"


def transient(phase):
    """The phase fails once, then answers normally; the script retries it in place."""
    sequence = [call for name in MANAGE for call in ([name, name] if name == phase else [name])]
    return row(
        "transient_" + phase.replace(" ", "_").replace("-", "_"),
        "manage",
        sequence,
        {phase: [err(REFUSED), SUCCESS[phase]]},
    )


def persistent(mode, phase):
    """The phase keeps failing. The second failure outlasts the 2s budget, so the
    timeout reports it rather than the first one."""
    order = MANAGE if mode == "manage" else VERIFY
    sequence = order[: order.index(phase)] + [phase, phase]
    return row(
        f"persistent_{mode}_" + phase.replace(" ", "_").replace("-", "_"),
        mode,
        sequence,
        {phase: [err("Error: first attempt failed"), err(REFUSED, delay=2.1)]},
        {"TIMEOUT_SECONDS": "2"},
        code=1,
        contains=[timed_out(phase, REFUSED)],
        lacks=["first attempt failed"],
    )


HEALTHY_VERIFY = row(
    "verify_healthy",
    "verify",
    VERIFY,
    contains=["Namespace remediation-orchestrator is registered with all five Keyword search attributes (verify)"],
)
ROWS = [
    HEALTHY_VERIFY,
    row("verify_healthy_api_key", "verify", VERIFY, env={"TEMPORAL_TLS": "true", "TEMPORAL_API_KEY": "secret-token"}),
    row("verify_healthy_mtls", "verify", VERIFY, env=MTLS_ENV),
    row(
        "manage_fresh",
        "manage",
        MANAGE,
        contains=["Namespace remediation-orchestrator is registered with all five Keyword search attributes (manage)"],
    ),
    row("manage_existing_namespace", "manage", MANAGE, {CREATE: [err(ALREADY_EXISTS), ok()]}),
    *[transient(phase) for phase in MANAGE],
    *[persistent("manage", phase) for phase in MANAGE],
    *[persistent("verify", phase) for phase in VERIFY],
    row(
        "verify_fresh_attributes",
        "verify",
        VERIFY,
        {LIST: [ok(FRESH_LIST)]},
        code=1,
        contains=["Search attribute CreatedBy has type 'none', expected Keyword (verify mode)"],
    ),
    row(
        "verify_wrong_type_last",
        "verify",
        VERIFY,
        {LIST: [ok(attribute_list(TenantUUID="INDEXED_VALUE_TYPE_TEXT"))]},
        code=1,
        contains=["Search attribute TenantUUID has type 'INDEXED_VALUE_TYPE_TEXT', expected Keyword (verify mode)"],
    ),
    row(
        "manage_deprecated_namespace",
        "manage",
        [CREATE, DESCRIBE_NS],
        {CREATE: [err(ALREADY_EXISTS)], DESCRIBE_NS: [ok(describe("NAMESPACE_STATE_DEPRECATED"))]},
        code=1,
        contains=[
            "Namespace remediation-orchestrator has state 'NAMESPACE_STATE_DEPRECATED', expected NAMESPACE_STATE_REGISTERED"
        ],
    ),
    row(
        "manage_type_conflict",
        "manage",
        [CREATE, DESCRIBE_NS, ADD],
        {ADD: [err(CONFLICT)]},
        code=1,
        contains=[CONFLICT],
    ),
    row(
        "manage_postcondition_missing",
        "manage",
        MANAGE,
        {LIST: [ok(FRESH_LIST)]},
        code=1,
        contains=["Search attribute CreatedBy has type 'none', expected Keyword (manage mode)"],
    ),
    row(
        "manage_postcondition_wrong_type",
        "manage",
        MANAGE,
        {LIST: [ok(attribute_list(ClusterID="INDEXED_VALUE_TYPE_TEXT", TenantUUID=None))]},
        code=1,
        contains=["Search attribute ClusterID has type 'INDEXED_VALUE_TYPE_TEXT', expected Keyword (manage mode)"],
    ),
    row(
        "slow_phase_exhausts_budget",
        "manage",
        [CREATE],
        {CREATE: [ok() | {"delay": 1.5}]},
        {"TIMEOUT_SECONDS": "1"},
        code=1,
        contains=[timed_out(DESCRIBE_NS, "Time budget exhausted before operator namespace describe")],
    ),
    row(
        "interval_clamped_to_budget",
        "verify",
        [DESCRIBE_NS],
        {DESCRIBE_NS: [err(REFUSED)]},
        {"TIMEOUT_SECONDS": "2", "INTERVAL_SECONDS": "60"},
        code=1,
        contains=[timed_out(DESCRIBE_NS, REFUSED)],
        max_seconds=6,
        watchdog=30,
    ),
    row("invalid_mode", "foo", [], code=1, contains=["MODE must be manage or verify, got 'foo'"]),
]


def flag(argv, name):
    return argv[argv.index(name) + 1] if name in argv else None


def check_row(case):
    outcome = run_script(case.responses, case.env, case.watchdog)
    label = f"{case.name}\n{outcome.output}"
    check.eq(outcome.code, case.code, label)
    check.eq([call["command"] for call in outcome.calls], case.calls, label)
    for text in case.contains:
        has(outcome.output, text, f"{case.name}: expected {text!r} in\n{outcome.output}")
    for text in case.lacks:
        lacks(outcome.output, text, f"{case.name}: unexpected {text!r} in\n{outcome.output}")
    if case.max_seconds:
        check.true(outcome.elapsed < case.max_seconds, f"{case.name}: took {outcome.elapsed:.1f}s")
    # The CLI reads TLS and API-key settings from the environment, so the key never reaches argv or logs.
    lacks(outcome.output, "secret-token", label)
    expected_env = {key: value for key, value in outcome.env.items() if key.startswith("TEMPORAL_")}
    for call in outcome.calls:
        args = call["argv"]
        lacks(json.dumps(args), "secret-token", label)
        check.eq(call["env"], expected_env, label)
        check.true("--disable-config-file" in args, label)
        check.false("--disable-config-env" in args, label)
        for name, value in [
            ("--output", "json"),
            ("--color", "never"),
            ("--address", "test:7233"),
            ("--namespace", "remediation-orchestrator"),
            ("--command-timeout", "5s"),
            ("--client-connect-timeout", "5s"),
        ]:
            check.eq(flag(args, name), value, f"{case.name}: {name} in {args}")
        if call["command"] == CREATE:
            check.eq(flag(args, "--retention"), "72h", label)
        if call["command"] == ADD:
            # One call carries all five pairs in order, so the CLI preflights the whole batch.
            pairs = [part for name in ATTRIBUTES for part in ["--name", name, "--type", "Keyword"]]
            check.eq(args[args.index("create") + 1 :], pairs, label)
        if case.env["MODE"] == "verify":
            check.false(call["command"].endswith("create"), label)
    return outcome


def _row_test(case):
    def test():
        check_row(case)

    test.__name__ = "test_script_" + case.name
    return test


for _case in ROWS:
    globals()["test_script_" + _case.name] = _row_test(_case)


def test_script_term_exits_143_during_a_command():
    # In a container the script is PID 1, which ignores an untrapped TERM.
    env = prepare(healthy({DESCRIBE_NS: [ok(DESCRIBE) | {"delay": 1}]}), {"MODE": "verify"})
    with subprocess.Popen(
        ["/bin/sh", chart() + "/" + SCRIPT],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        start_new_session=True,
    ) as process:
        try:
            deadline = time.monotonic() + 10
            while not _recorded(env):
                if time.monotonic() > deadline:
                    fail("the script never called the fake Temporal CLI")
                time.sleep(0.05)
            sent = time.monotonic()
            os.kill(process.pid, signal.SIGTERM)
            output, _ = process.communicate(timeout=5)
            elapsed = time.monotonic() - sent
        finally:
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGKILL)
                process.communicate()
    check.eq(process.returncode, 143, output)
    check.true(elapsed < 3, f"exit took {elapsed:.1f}s after TERM")
    check.eq([call["command"] for call in calls(env)], [DESCRIBE_NS], output)


def _recorded(env):
    try:
        return bool(calls(env))
    except ValueError:  # The fake is still writing the state file.
        return False
