# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check rendered PostgreSQL readiness and the Temporal Job's retry settings.

Loaded by test_bootstrap.py, these real-Helm cases cover credential and security
wiring, timing budgets and conditional enablement without contacting services.
The migrate Job waits for PostgreSQL in a wait-postgres init container; the
Temporal Job has no init container and retries inside its own script, whose
execution is covered in temporal_script.py. PostgreSQL retry behavior belongs to
the Go client tests.
"""

import json
from nrotest.helpers import check, has, lacks
from bootstrap_fixtures import (
    A64,
    B64,
    envmap,
    fixture,
    init,
    jobs,
    next_named,
    ok,
    render,
    render_fail,
    temporal_container,
)


def temporal_values(js, *names):
    environment = envmap(temporal_container(js["temporal"]))
    return [environment[name]["value"] for name in names]


def test_default_init_containers():
    js = jobs()
    pod = js["migrate"]["spec"]["template"]["spec"]
    check.eq([container["name"] for container in pod["initContainers"]], ["wait-postgres"])
    postgres = init(js["migrate"], "wait-postgres")
    check.eq(postgres["imagePullPolicy"], "IfNotPresent")
    check.eq(postgres["securityContext"]["readOnlyRootFilesystem"], True)
    check.eq(postgres["securityContext"]["allowPrivilegeEscalation"], False)
    check.eq(postgres["securityContext"]["capabilities"], {"drop": ["ALL"]})
    check.eq(postgres["resources"]["requests"], {"cpu": "10m", "memory": "32Mi"})
    check.true("memory" in postgres["resources"]["limits"])
    check.eq(next_named(pod.get("volumes", []), "nro-tools"), None)
    migrate = pod["containers"][0]
    check.eq(postgres["image"], migrate["image"])
    check.eq(postgres["image"], "registry.example.invalid/remediation-orchestrator:user-build")
    check.eq(postgres["securityContext"], migrate["securityContext"])
    check.eq(postgres["volumeMounts"], migrate["volumeMounts"])
    check.eq(postgres["command"], ["/bin/database-ready"])
    check.eq(postgres["args"], ["--wait-seconds", "300", "--interval-seconds", "3", "--timeout-seconds", "10"])
    ok(
        "PostgreSQL credentials and Secret identity",
        js,
        'init(.migrate; "wait-postgres") | envmap | '
        '.MAESTRO_DB_CONNECTION_STRING.valueFrom.secretKeyRef == {"name":"remediation-orchestrator-db","key":"uri"} and '
        '.READINESS_SECRET_NAMESPACE.value == "test-ns" and '
        '.READINESS_SECRET_NAME.value == "remediation-orchestrator-db" and .READINESS_SECRET_KEY.value == "uri" and '
        '(has("READINESS_TIMEOUT_SECONDS") or has("READINESS_INTERVAL_SECONDS") or has("READINESS_ATTEMPT_TIMEOUT_SECONDS") | not)',
    )
    check.eq(js["temporal"]["spec"]["template"]["spec"].get("initContainers"), None)
    check.eq(
        temporal_values(js, "MODE", "TIMEOUT_SECONDS", "INTERVAL_SECONDS", "COMMAND_TIMEOUT_SECONDS"),
        ["verify", "300", "3", "20"],
    )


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
    for c in pod["containers"] + pod.get("initContainers", []):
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
    check.eq(temporal_container(js["temporal"])["securityContext"]["runAsUser"], 20001)


def test_deadline_and_interval_are_projected():
    js = jobs(["--set", "readiness.timeoutSeconds=90,readiness.intervalSeconds=7"])
    check.eq(
        init(js["migrate"], "wait-postgres")["args"],
        ["--wait-seconds", "90", "--interval-seconds", "7", "--timeout-seconds", "10"],
    )
    check.eq(temporal_values(js, "TIMEOUT_SECONDS", "INTERVAL_SECONDS"), ["90", "7"])


def test_attempt_timeout_is_projected_to_wait_postgres_only():
    baseline = jobs()
    for args, expected in [([], "10"), (["--set", "readiness.attemptTimeoutSeconds=25"], "25")]:
        js = jobs(args)
        postgres = init(js["migrate"], "wait-postgres")
        check.eq(postgres["args"], ["--wait-seconds", "300", "--interval-seconds", "3", "--timeout-seconds", expected])
        ok(
            "timing environment stays out of wait-postgres",
            js,
            'init(.migrate; "wait-postgres") | envmap | '
            'has("READINESS_TIMEOUT_SECONDS") or has("READINESS_INTERVAL_SECONDS") or has("READINESS_ATTEMPT_TIMEOUT_SECONDS") | not',
        )
        check.eq(js["temporal"], baseline["temporal"])


def test_readiness_budget_validation():
    # Readiness time plus the reserved migration headroom must be strictly below the
    # Job deadline: with the default 60s headroom and 600s deadline, 539 + 60 is
    # accepted and 540 + 60 is rejected.
    # The Temporal Job's own budget check is off where it would mask the migrate boundary.
    for setting in [
        "readiness.timeoutSeconds=539",
        "readiness.timeoutSeconds=600,readiness.migrationHeadroomSeconds=0,jobs.activeDeadlineSeconds=601,temporal.job.enabled=false",
        "readiness.attemptTimeoutSeconds=300,readiness.intervalSeconds=300",
        "readiness.enabled=false,readiness.timeoutSeconds=900,temporal.job.enabled=false",
        "migrations.enabled=false,readiness.timeoutSeconds=579",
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


def test_temporal_budget_validation():
    # The Temporal Job retries for readiness.timeoutSeconds whatever readiness.enabled
    # and migrations.enabled say, and its last command may run commandTimeoutSeconds longer.
    budget = (
        "readiness.timeoutSeconds plus temporal.commandTimeoutSeconds must be less than jobs.activeDeadlineSeconds"
        " (%s): the Temporal Job's last command may finish that long after its retry budget"
    )
    for toggle in ["migrations.enabled=false", "readiness.enabled=false"]:
        for setting, message in [
            ("readiness.timeoutSeconds=580", budget % "580 + 20 >= 600"),
            ("temporal.commandTimeoutSeconds=100,jobs.activeDeadlineSeconds=400", budget % "300 + 100 >= 400"),
        ]:
            has(render_fail(["--set", toggle + "," + setting]), message)
        # Only the Job deadline bounds commandTimeoutSeconds; pauses are clamped by the script.
        render(["--set", toggle + ",readiness.timeoutSeconds=10"])
        render(["--set", toggle + ",readiness.timeoutSeconds=100,temporal.commandTimeoutSeconds=101"])
        render(["--set", toggle + ",readiness.intervalSeconds=301"])
    render(["--set", "temporal.job.enabled=false,migrations.enabled=false,readiness.timeoutSeconds=900"])


def test_manage_mode_is_passed_to_temporal_job():
    check.eq(
        temporal_values(jobs(["-f", fixture("manage")]), "MODE", "NAMESPACE_RETENTION"),
        ["manage", "24h"],
    )


def test_disabled_temporal_job_still_renders_migrate_job():
    js = jobs(["-f", fixture("temporal-job-disabled")])
    check.eq(sorted(js.keys()), ["migrate"])
    check.true(init(js["migrate"], "wait-postgres") is not None)
    check.eq(js["migrate"], jobs()["migrate"])
    lacks(json.dumps(js), "TEMPORAL_ADDRESS")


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
    has(
        render_fail(["-f", fixture("temporal-job-disabled"), "--set", "temporal.management=manage"]),
        "temporal.management=manage requires temporal.job.enabled=true: with the Temporal Job off nothing would"
        " create a missing namespace or search attribute; prepare them outside this chart and set"
        " temporal.management: verify",
    )


def test_enabled_temporal_job_requires_temporal_settings():
    for key in ["address", "namespace"]:
        has(render_fail(["--set", "temporal." + key + "="]), "at '/temporal/" + key + "': minLength: got 0, want 1")
    has(
        render_fail(["--set", "temporal.auth.mode=apiKey"]),
        "apiKey authentication requires apiKey.existingSecret and no mtls settings",
    )


def test_toggling_readiness_changes_job_names():
    # readiness.enabled only adds or removes wait-postgres; the Temporal Job retries on its own.
    enabled, disabled = jobs(), jobs(["--set", "readiness.enabled=false"])
    check.ne(enabled["migrate"]["metadata"]["name"], disabled["migrate"]["metadata"]["name"])
    check.eq(disabled["temporal"], enabled["temporal"])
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
                check.eq(changed["temporal"]["spec"]["template"]["spec"].get("initContainers"), None)
