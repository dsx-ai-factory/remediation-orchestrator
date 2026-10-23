# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check rendered PostgreSQL and Temporal readiness init-container contracts.

Loaded by test_bootstrap.py, these real-Helm cases cover credential and security
wiring, timing budgets and conditional enablement without contacting services.
Temporal retry execution is covered separately in temporal_reconciliation.py;
PostgreSQL retry behavior belongs to the Go client tests.
"""

import json
from nrotest.helpers import check, has, lacks
from bootstrap_fixtures import (
    A64,
    ADMIN_IMAGE,
    B64,
    MOUNTED_COMMAND,
    fixture,
    init,
    jobs,
    next_named,
    ok,
    render,
    render_fail,
)


def test_default_init_containers():
    js = jobs()
    for component, name in [("migrate", "wait-postgres"), ("temporal", "wait-temporal")]:
        pod = js[component]["spec"]["template"]["spec"]
        check.eq([container["name"] for container in pod["initContainers"]], [name])
        init_container = init(js[component], name)
        check.eq(init_container["imagePullPolicy"], "IfNotPresent")
        check.eq(init_container["securityContext"]["readOnlyRootFilesystem"], True)
        check.eq(init_container["securityContext"]["allowPrivilegeEscalation"], False)
        check.eq(init_container["securityContext"]["capabilities"], {"drop": ["ALL"]})
        check.eq(init_container["resources"]["requests"], {"cpu": "10m", "memory": "32Mi"})
        check.true("memory" in init_container["resources"]["limits"])
        check.eq(next_named(pod.get("volumes", []), "nro-tools"), None)
    postgres = init(js["migrate"], "wait-postgres")
    migrate = js["migrate"]["spec"]["template"]["spec"]["containers"][0]
    check.eq(postgres["image"], migrate["image"])
    check.eq(postgres["image"], "registry.example.invalid/remediation-orchestrator:user-build")
    check.eq(postgres["securityContext"], migrate["securityContext"])
    check.eq(postgres["volumeMounts"], migrate["volumeMounts"])
    check.eq(postgres["command"], ["/bin/database-ready"])
    check.eq(postgres["args"], ["--wait-seconds", "300", "--interval-seconds", "3", "--timeout-seconds", "10"])
    temporal = init(js["temporal"], "wait-temporal")
    check.eq(temporal["image"], ADMIN_IMAGE)
    check.eq(
        temporal["command"] + temporal.get("args", []),
        MOUNTED_COMMAND + ["wait-temporal"],
    )
    ok(
        "PostgreSQL credentials and Secret identity",
        js,
        'init(.migrate; "wait-postgres") | envmap | '
        '.MAESTRO_DB_CONNECTION_STRING.valueFrom.secretKeyRef == {"name":"remediation-orchestrator-db","key":"uri"} and '
        '.READINESS_SECRET_NAMESPACE.value == "test-ns" and '
        '.READINESS_SECRET_NAME.value == "remediation-orchestrator-db" and .READINESS_SECRET_KEY.value == "uri" and '
        '(has("READINESS_TIMEOUT_SECONDS") or has("READINESS_INTERVAL_SECONDS") or has("READINESS_ATTEMPT_TIMEOUT_SECONDS") | not)',
    )
    ok(
        "Temporal defaults",
        js,
        'init(.temporal; "wait-temporal") | envmap | '
        '.TEMPORAL_ADDRESS.value == "temporal-frontend:7233" and .TEMPORAL_NAMESPACE.value == "remediation-orchestrator" and '
        '.NAMESPACE_MODE.value == "verify" and .READINESS_TIMEOUT_SECONDS.value == "300"',
    )
    check.eq(init(js["migrate"], "wait-temporal"), None)
    check.eq(init(js["temporal"], "wait-postgres"), None)


def test_readiness_disabled():
    for job in jobs(["--set", "readiness.enabled=false"]).values():
        check.eq(job["spec"]["template"]["spec"].get("initContainers"), None)


def test_disabled_matches_pre_readiness_main_containers():
    enabled, disabled = jobs(), jobs(["--set", "readiness.enabled=false"])
    for key in enabled:
        check.eq(
            enabled[key]["spec"]["template"]["spec"]["containers"],
            disabled[key]["spec"]["template"]["spec"]["containers"],
        )


def test_tools_configuration_only_required_when_executed():
    for setting in [
        "temporal.job.enabled=false",
        "temporal.job.enabled=false,migrations.enabled=false",
        "temporal.job.enabled=false,readiness.enabled=false",
    ]:
        render(
            ["--set", setting, "--set", "adminTools.image.repository=,adminTools.image.tag=,adminTools.image.digest="]
        )
    for setting in [
        "readiness.enabled=false",
        "migrations.enabled=false",
        "migrations.enabled=false,readiness.enabled=false",
    ]:
        render_fail(
            ["--set", setting, "--set", "adminTools.image.repository=,adminTools.image.tag=,adminTools.image.digest="]
        )


def test_custom_users_and_omitted_fsgroup():
    for job in jobs(["--set", "securityContext.runAsUser=20001,podSecurityContext.fsGroup=null"]).values():
        pod = job["spec"]["template"]["spec"]
        check.eq(pod["securityContext"].get("fsGroup"), None)
        for container in pod["containers"] + pod.get("initContainers", []):
            check.eq(container["securityContext"].get("runAsUser", pod["securityContext"].get("runAsUser")), 20001)


def test_nonroot_without_explicit_user():
    for job in jobs(
        [
            "--set",
            "securityContext.runAsUser=null,podSecurityContext.runAsUser=null,podSecurityContext.runAsNonRoot=true,podSecurityContext.fsGroup=null",
        ]
    ).values():
        pod = job["spec"]["template"]["spec"]
        check.eq(pod["securityContext"].get("runAsUser"), None)
        check.eq(pod["securityContext"].get("fsGroup"), None)
        check.eq(pod["securityContext"]["runAsNonRoot"], True)


def test_migration_secret_override_and_tls_mounts_reach_wait_postgres():
    js = jobs(
        [
            "-f",
            fixture("database-tls"),
            "--set",
            "migrations.existingSecret=migration-db,migrations.connectionStringKey=dsn",
        ]
    )
    ok(
        "wait-postgres secret and mounts",
        js,
        """init(.migrate; "wait-postgres") as $c |
      ($c | envmap) as $e |
      $e.MAESTRO_DB_CONNECTION_STRING.valueFrom.secretKeyRef == {"name":"migration-db","key":"dsn"} and
      $e.READINESS_SECRET_NAME.value == "migration-db" and $e.READINESS_SECRET_KEY.value == "dsn" and
      any($c.volumeMounts[]; . == {"name":"database-tls","mountPath":"/database-tls","readOnly":true}) and
      ($c.volumeMounts == .migrate.spec.template.spec.containers[0].volumeMounts)""",
    )


def test_tools_image_digest_and_default_numeric_user():
    js = jobs(["--set", "adminTools.image.tag=", "--set", "adminTools.image.digest=sha256:" + B64])
    pod = js["temporal"]["spec"]["template"]["spec"]
    for c in pod["containers"] + pod["initContainers"]:
        check.eq(c["image"], "temporalio/admin-tools@sha256:" + B64)
        check.eq(c["securityContext"].get("runAsUser", pod["securityContext"].get("runAsUser")), 10001)


def test_wait_postgres_shares_app_image_and_security_context():
    js = jobs(
        ["--set", "image.tag=,image.digest=sha256:" + B64 + ",image.pullPolicy=Always,securityContext.runAsUser=20001"]
    )
    migrate = js["migrate"]["spec"]["template"]["spec"]["containers"][0]
    postgres = init(js["migrate"], "wait-postgres")
    check.eq(postgres["image"], "registry.example.invalid/remediation-orchestrator@sha256:" + B64)
    for key in ["image", "imagePullPolicy", "securityContext", "volumeMounts"]:
        check.eq(postgres[key], migrate[key], key)
    check.eq(postgres["imagePullPolicy"], "Always")
    check.eq(postgres["securityContext"]["runAsUser"], 20001)
    check.eq(init(js["temporal"], "wait-temporal")["securityContext"]["runAsUser"], 20001)


def test_deadline_and_interval_are_projected():
    js = jobs(["--set", "readiness.timeoutSeconds=90,readiness.intervalSeconds=7"])
    check.eq(
        init(js["migrate"], "wait-postgres")["args"],
        ["--wait-seconds", "90", "--interval-seconds", "7", "--timeout-seconds", "10"],
    )
    ok(
        "Temporal deadline and interval",
        js,
        'init(.temporal; "wait-temporal") | envmap | .READINESS_TIMEOUT_SECONDS.value == "90" and .READINESS_INTERVAL_SECONDS.value == "7"',
    )


def test_attempt_timeout_is_projected_to_wait_postgres_only():
    for args, expected in [([], "10"), (["--set", "readiness.attemptTimeoutSeconds=25"], "25")]:
        js = jobs(args)
        postgres = init(js["migrate"], "wait-postgres")
        check.eq(postgres["args"], ["--wait-seconds", "300", "--interval-seconds", "3", "--timeout-seconds", expected])
        ok(
            "timing environment belongs only to Temporal",
            js,
            '(init(.migrate; "wait-postgres") | envmap | '
            'has("READINESS_TIMEOUT_SECONDS") or has("READINESS_INTERVAL_SECONDS") or has("READINESS_ATTEMPT_TIMEOUT_SECONDS") | not) and '
            '(init(.temporal; "wait-temporal") | envmap | has("READINESS_ATTEMPT_TIMEOUT_SECONDS") | not)',
        )


def test_readiness_budget_validation():
    # Readiness time plus the reserved migration headroom must be strictly below the
    # Job deadline: with the default 60s headroom and 600s deadline, 539 + 60 is
    # accepted and 540 + 60 is rejected.
    for setting in [
        "readiness.timeoutSeconds=539",
        "readiness.timeoutSeconds=600,readiness.migrationHeadroomSeconds=0,jobs.activeDeadlineSeconds=601",
        "readiness.attemptTimeoutSeconds=300,readiness.intervalSeconds=300",
        "readiness.enabled=false,readiness.timeoutSeconds=900",
        "migrations.enabled=false,readiness.timeoutSeconds=900",
    ]:
        render(["--set", setting])
    budget = (
        "readiness.timeoutSeconds plus readiness.migrationHeadroomSeconds must be less than jobs.activeDeadlineSeconds"
    )
    for setting, message in [
        ("readiness.timeoutSeconds=540", budget + " (540 + 60 >= 600)"),
        ("readiness.migrationHeadroomSeconds=300", budget + " (300 + 300 >= 600)"),
        ("jobs.activeDeadlineSeconds=360", budget + " (300 + 60 >= 360)"),
        (
            "readiness.attemptTimeoutSeconds=301",
            "readiness.attemptTimeoutSeconds must not exceed readiness.timeoutSeconds (301 > 300)",
        ),
        (
            "readiness.intervalSeconds=301",
            "readiness.intervalSeconds must not exceed readiness.timeoutSeconds (301 > 300)",
        ),
    ]:
        has(render_fail(["--set", setting]), message)


def test_manage_mode_is_passed_to_wait_temporal():
    ok(
        "manage mode",
        jobs(["-f", fixture("manage")]),
        '(init(.temporal; "wait-temporal") | envmap).NAMESPACE_MODE.value == "manage"',
    )


def test_wait_temporal_auth_and_tls():
    ok(
        "mtls",
        jobs(["-f", fixture("mtls")]),
        """init(.temporal; "wait-temporal") as $c | ($c | envmap) as $e |
      $e.AUTH_MODE.value == "mtls" and $e.TLS_CA_KEY.value == "ca.pem" and $e.TLS_SERVER_NAME.value == "temporal.example.invalid" and
      any($c.volumeMounts[]; . == {"name":"temporal-tls","mountPath":"/temporal-tls","readOnly":true}) and
      $c.volumeMounts == .temporal.spec.template.spec.containers[0].volumeMounts""",
    )
    ok(
        "apiKey",
        jobs(["-f", fixture("api-key")]),
        '(init(.temporal; "wait-temporal") | envmap).TEMPORAL_API_KEY as $k | $k.valueFrom.secretKeyRef == {"name":"temporal-api-key","key":"token"} and ($k | has("value") | not)',
    )


def test_disabled_temporal_job_still_renders_migrate_job():
    js = jobs(["-f", fixture("temporal-job-disabled")])
    check.eq(sorted(js.keys()), ["migrate"])
    check.true(init(js["migrate"], "wait-postgres") is not None)
    check.eq(js["migrate"], jobs()["migrate"])
    lacks(json.dumps(js), "wait-temporal")


def test_disabled_temporal_job_needs_no_temporal_settings():
    disabled = ["-f", fixture("temporal-job-disabled")]
    base = jobs(disabled)
    for setting in [
        "temporal.auth.mode=apiKey",
        "temporal.auth.mode=mtls",
        "temporal.auth.apiKey.existingSecret=token",
        "temporal.auth.mtls.existingSecret=client",
        "temporal.auth.mtls.caKey=ca.pem",
    ]:
        check.eq(jobs([*disabled, "--set", setting]), base)
    has(
        render_fail([*disabled, "--set-json", "temporal.address=7233"]),
        "at '/temporal/address': got number, want string",
    )
    has(
        render_fail([*disabled, "--set", "temporal.auth.mode=token"]),
        "at '/temporal/auth/mode': value must be one of 'none', 'apiKey', 'mtls'",
    )


def test_disabled_temporal_job_rejects_manage_modes():
    for key, message in [
        (
            "namespaceManagement",
            "with the Temporal Job off nothing would manage the namespace; create it outside this chart and set the mode to verify",
        ),
        (
            "searchAttributes",
            "with the Temporal Job off nothing would manage the search attributes; register them outside this chart and set the mode to verify",
        ),
    ]:
        has(
            render_fail(["-f", fixture("temporal-job-disabled"), "--set", "temporal." + key + ".mode=manage"]),
            "temporal." + key + ".mode=manage requires temporal.job.enabled=true: " + message,
        )


def test_enabled_temporal_job_requires_temporal_settings():
    for key in ["address", "namespace"]:
        has(render_fail(["--set", "temporal." + key + "="]), "at '/temporal/" + key + "': minLength: got 0, want 1")
    has(
        render_fail(["--set", "temporal.auth.mode=apiKey"]),
        "apiKey authentication requires apiKey.existingSecret and no mtls settings",
    )


def test_toggling_readiness_changes_job_names():
    enabled, disabled = jobs(), jobs(["--set", "readiness.enabled=false"])
    for key in enabled:
        check.ne(enabled[key]["metadata"]["name"], disabled[key]["metadata"]["name"])
    check.eq(disabled, jobs(["--set", "readiness.enabled=false"]))


def test_readiness_settings_change_only_their_job_names():
    baseline = jobs()
    for setting, affected in [
        ("readiness.timeoutSeconds=60", ["migrate", "temporal"]),
        ("readiness.intervalSeconds=5", ["migrate", "temporal"]),
        ("readiness.attemptTimeoutSeconds=5", ["migrate"]),
    ]:
        changed = jobs(["--set", setting])
        for key in baseline:
            check.eq(
                changed[key]["metadata"]["name"] == baseline[key]["metadata"]["name"], key not in affected, setting
            )


def test_invalid_readiness_values():
    for setting in [
        "readiness.timeoutSeconds=0",
        "readiness.intervalSeconds=0",
        "readiness.attemptTimeoutSeconds=0",
        "readiness.attemptTimeoutSeconds=ten",
        "readiness.migrationHeadroomSeconds=-1",
        "readiness.migrationHeadroomSeconds=1.5",
        "readiness.postgres.runAsUser=0",
        "readiness.postgres.runAsUser=postgres",
        "readiness.postgres.image.repository=",
        "readiness.postgres.image.tag=",
        "readiness.postgres.image.digest=sha256:" + A64,
        "readiness.enabled=maybe",
        "readiness.typo=value",
    ]:
        render_fail(["--set", setting])
    for key in ["attemptTimeoutSeconds", "migrationHeadroomSeconds"]:
        has(render_fail(["--set", "readiness." + key + "=null"]), "at '/readiness': missing property '" + key + "'")


def test_tools_image_changes_only_jobs_that_execute_tools():
    for settings in [
        [],
        ["--set", "readiness.enabled=false"],
        ["--set", "temporal.job.enabled=false"],
        ["--set", "temporal.job.enabled=false,readiness.enabled=false"],
    ]:
        baseline = jobs(settings)
        for image_setting in [
            "adminTools.image.tag=next,adminTools.image.digest=",
            "adminTools.image.repository=registry.example.invalid/other-tools",
            "adminTools.image.pullPolicy=Always",
            "adminTools.image.tag=,adminTools.image.digest=sha256:" + B64,
        ]:
            changed = jobs(settings + ["--set", image_setting])
            check.eq(changed["migrate"], baseline["migrate"], image_setting)
            if "temporal" in baseline:
                check.ne(
                    changed["temporal"]["metadata"]["name"], baseline["temporal"]["metadata"]["name"], image_setting
                )
                pod = changed["temporal"]["spec"]["template"]["spec"]
                check.true(all(c["image"] == pod["containers"][0]["image"] for c in pod.get("initContainers", [])))


def test_scripts_are_bounded_and_quiet():
    # Jobs invoke binaries or Python tasks directly, without shell tracing.
    # PostgreSQL retry/deadline behavior is covered by the Go client tests.
    for job in jobs().values():
        pod = job["spec"]["template"]["spec"]
        for container in pod["containers"] + pod.get("initContainers", []):
            check.true(
                container["command"] in [["/bin/maestro"], ["/bin/database-ready"]]
                or container["command"][:4] == MOUNTED_COMMAND
            )
            lacks(json.dumps(container.get("args", [])), "set -x")
