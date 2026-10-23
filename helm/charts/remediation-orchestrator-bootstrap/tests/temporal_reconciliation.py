# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Exercise Temporal prerequisite reconciliation and readiness task behavior.

Loaded by test_bootstrap.py, these cases use stateful fake CLI responses to check
verify/manage mutations, race handling and bounded failures without live services.
They test task execution separately from rendered chart wiring and packaging.
"""

import json
import os
from nrotest.helpers import check, has, lacks, read_text, temp_dir, write_text
from temporal_fixtures import count_call, no_create, run_script, run_wait, valid_state


def test_verify_and_auth_modes():
    for auth in ["none", "apiKey", "mtls"]:
        outcome = run_script(valid_state(), extra={"AUTH_MODE": auth, "TEMPORAL_API_KEY": "secret-token"})
        check.eq(len(outcome.final["calls"]), 2)
        no_create(outcome)


def test_manage_creates_and_is_idempotent():
    outcome = run_script({"namespace": False}, extra={"NAMESPACE_MODE": "manage", "ATTRIBUTES_MODE": "manage"})
    check.eq(outcome.final["attributes"], valid_state()["attributes"])
    state = dict(outcome.final)
    state["calls"] = []
    no_create(run_script(state, extra={"NAMESPACE_MODE": "manage", "ATTRIBUTES_MODE": "manage"}))


def test_manage_creation_on_the_last_attempt_is_checked():
    for attempts, failures in [(1, 0), (12, 11)]:
        outcome = run_script(
            {"namespace": False, "transient_failures": failures},
            extra={"NAMESPACE_MODE": "manage", "ATTRIBUTES_MODE": "manage", "RETRY_ATTEMPTS": str(attempts)},
        )
        count_call(outcome, ["namespace", "create"], 1)
        count_call(outcome, ["namespace", "describe"], attempts + 1)


def test_script_scratch_files_are_isolated_and_removed():
    directory = temp_dir(prefix="shared scratch ")
    names = ["namespace.json", "namespaces.json", "attributes.json"]
    for name in names:
        write_text(directory + "/" + name, "keep existing file")
    for state, good in [(valid_state(), True), ({"namespace": False}, False)]:
        run_script(state, good, {"TMPDIR": directory})
        check.eq(sorted(os.listdir(directory)), sorted(names))
    for name in names:
        check.eq(read_text(directory + "/" + name), "keep existing file")


def test_wrong_type_fails():
    for mode in ["verify", "manage"]:
        state = valid_state()
        state["attributes"]["ClusterID"] = "Text"
        outcome = run_script(state, False, {"ATTRIBUTES_MODE": mode})
        has(outcome.result.stderr, "wrong type Text")
        no_create(outcome)


def test_verify_missing_fails_without_mutation():
    no_create(run_script({"namespace": True, "attributes": {}}, False))


def test_conflict_preflight_before_any_creation():
    no_create(
        run_script({"namespace": True, "attributes": {"TenantUUID": "Text"}}, False, {"ATTRIBUTES_MODE": "manage"})
    )


def test_create_failure_cannot_be_swallowed():
    run_script(
        {"namespace": True, "create_failure": True}, False, {"NAMESPACE_MODE": "manage", "ATTRIBUTES_MODE": "manage"}
    )
    outcome = run_script(
        {"namespace": False, "namespace_create_failure": True},
        False,
        {"NAMESPACE_MODE": "manage", "ATTRIBUTES_MODE": "manage"},
    )
    count_call(outcome, ["namespace", "create"], 1)
    count_call(outcome, ["namespace", "describe"], 3)
    has(
        outcome.result.stderr,
        "could not be described after 2 attempts (temporal.retry.attempts); creation was attempted but no later describe confirmed it",
    )


def test_create_race_is_rechecked():
    outcome = run_script({"namespace": True, "create_race": True}, extra={"ATTRIBUTES_MODE": "manage"})
    check.eq(outcome.final["attributes"], valid_state()["attributes"])


def test_created_wrong_type_fails_postcondition():
    run_script({"namespace": True, "created_type": "Text"}, False, {"ATTRIBUTES_MODE": "manage"})


def test_malformed_json_fails():
    for bad in [
        "not json",
        "{}",
        "[]",
        '{"customAttributes":null}',
        '{"customAttributes":{"CreatedBy":false}}',
        '{"customAttributes":{"CreatedBy":"Keyword"}} {}',
    ]:
        run_script({"namespace": True, "malformed": bad}, False, {"ATTRIBUTES_MODE": "manage"})


def test_auth_error_never_creates():
    no_create(run_script({"auth_error": True}, False, {"NAMESPACE_MODE": "manage"}))


def test_manage_retries_transient_connection_failure():
    state = valid_state()
    state["transient_failures"] = 1
    outcome = run_script(state, extra={"NAMESPACE_MODE": "manage"})
    count_call(outcome, ["namespace", "describe"], 2)
    check.true(["namespace", "list"] in outcome.final["calls"])
    no_create(outcome)


def test_manage_retries_existing_namespace_describe_failure():
    state = valid_state()
    state["transient_describe_failures"] = 1
    outcome = run_script(state, extra={"NAMESPACE_MODE": "manage"})
    count_call(outcome, ["namespace", "describe"], 2)
    no_create(outcome)


def test_manage_exhausted_connection_failures_never_create():
    state = valid_state()
    state["transient_failures"] = 5
    outcome = run_script(state, False, {"NAMESPACE_MODE": "manage"})
    count_call(outcome, ["namespace", "describe"], 2)
    count_call(outcome, ["namespace", "list"], 2)
    has(
        outcome.result.stderr,
        "Temporal namespace remediation-orchestrator at test:7233 could not be described after 2 attempts (temporal.retry.attempts); check the CLI errors above, temporal.address and the Temporal credentials",
    )
    no_create(outcome)


def test_verify_missing_namespace_names_manage_mode():
    outcome = run_script({"namespace": False}, False)
    no_create(outcome)
    has(
        outcome.result.stderr,
        "Temporal namespace remediation-orchestrator at test:7233 could not be described after 2 attempts (temporal.retry.attempts)",
    )
    has(
        outcome.result.stderr,
        "verify mode never creates the namespace, so create it, or set temporal.management: manage in the Helmfile state (temporal.namespaceManagement.mode: manage with plain Helm)",
    )


def test_namespace_must_be_registered():
    state = valid_state()
    state["namespace_state"] = "Deprecated"
    run_script(state, False)


def test_temporal_verify_uses_describe():
    outcome = run_wait(2)
    check.eq(len(outcome.final["calls"]), 3)
    for call in outcome.final["calls"]:
        check.eq(call, ["namespace", "describe"])


def test_temporal_manage_uses_cluster_health():
    outcome = run_wait(1, extra={"NAMESPACE_MODE": "manage"})
    check.eq(len(outcome.final["calls"]), 2)
    for call in outcome.final["calls"]:
        check.eq(call, ["cluster", "health"])


def test_temporal_auth_flags_and_secret_stays_out_of_args():
    outcome = run_wait(extra={"AUTH_MODE": "apiKey", "TEMPORAL_API_KEY": "secret-token"})
    check.true("--tls" in outcome.final["argv"][0])
    lacks(json.dumps(outcome.final["argv"]), "secret-token")
    outcome = run_wait(
        extra={"AUTH_MODE": "mtls", "TLS_CA_KEY": "ca.pem", "TLS_SERVER_NAME": "temporal.example.invalid"}
    )
    for flag, value in [
        ("--tls-cert-path", "/temporal-tls/client.crt"),
        ("--tls-key-path", "/temporal-tls/client.key"),
        ("--tls-ca-path", "/temporal-tls/ca.crt"),
        ("--tls-server-name", "temporal.example.invalid"),
    ]:
        args = outcome.final["argv"][0]
        check.eq(args[args.index(flag) + 1], value)


def test_temporal_deadline_exits_one_with_message():
    for mode in ["verify", "manage"]:
        outcome = run_wait(
            1000000,
            False,
            {
                "NAMESPACE_MODE": mode,
                "READINESS_TIMEOUT_SECONDS": "1",
                "READINESS_INTERVAL_SECONDS": "1",
                "COMMAND_TIMEOUT": "1s",
            },
            watchdog=20,
        )
        check.eq(outcome.result.returncode, 1)
        has(outcome.result.stderr, "was not ready within 1s")
        has(outcome.result.stderr, "connection refused")


def test_unsupported_auth_mode_fails_immediately():
    outcome = run_wait(good=False, extra={"AUTH_MODE": "bogus"})
    has(outcome.result.stderr, "Unsupported authentication mode")
    check.eq(outcome.final.get("calls", []), [])


def test_namespace_concurrent_creator_is_verified():
    outcome = run_script(
        {"namespace": False, "namespace_create_race": True},
        extra={"NAMESPACE_MODE": "manage", "ATTRIBUTES_MODE": "manage"},
    )
    count_call(outcome, ["namespace", "create"], 1)
    count_call(outcome, ["namespace", "describe"], 2)
    check.eq(outcome.final["attributes"], valid_state()["attributes"])


def test_malformed_namespace_responses_never_create():
    for response in [
        "not json",
        "{}",
        "[]",
        '{"namespaceInfo":{"name":"other","state":"Registered"}}',
        '{"namespaceInfo":null}',
    ]:
        state = valid_state()
        state["namespace_response"] = response
        no_create(run_script(state, False, {"NAMESPACE_MODE": "manage"}))
    for response in ["not json", "{}", "null", '[{"namespaceInfo":null}]', '[{"namespaceInfo":{"name":false}}]']:
        no_create(
            run_script({"namespace": False, "namespaces_response": response}, False, {"NAMESPACE_MODE": "manage"})
        )
