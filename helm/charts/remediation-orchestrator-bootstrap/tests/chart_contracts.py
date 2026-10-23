# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check rendered bootstrap resources, credentials and content-derived Job names.

Loaded by test_bootstrap.py, these cases use real Helm to exercise accepted and
rejected chart values without a cluster. Readiness wiring and mounted Python
execution have separate case modules.
"""

import json
from nrotest.helpers import check, has, test_env
from bootstrap_fixtures import (
    A64,
    B64,
    MOUNTED_COMMAND,
    fixture,
    init,
    jobs,
    next_named,
    ok,
    parse_manifests,
    render,
    render_fail,
)


def test_manifest_parser_preserves_unicode_line_separators():
    value = "a\u0085b\u2028c\u2029d"
    document = {"value": value}
    check.eq(parse_manifests(json.dumps(document), test_env()), [document])


def test_job_contract():
    docs = render()
    check.eq(sorted({doc["kind"] for doc in docs}), ["ConfigMap", "Job", "ServiceAccount"])
    jobs_by_component = jobs()
    check.eq(sorted(jobs_by_component.keys()), ["migrate", "temporal"])
    ok(
        "Job contract",
        jobs_by_component,
        """all(.[];
      (.metadata.annotations | has("helm.sh/hook") | not) and
      (.spec | has("ttlSecondsAfterFinished") | not) and
      .spec.activeDeadlineSeconds == 600 and
      .spec.template.spec.automountServiceAccountToken == false and
      .spec.template.spec.securityContext.runAsNonRoot == true and
      .metadata.namespace == "test-ns" and (.metadata.name | length) <= 63)""",
    )
    pod = jobs_by_component["migrate"]["spec"]["template"]["spec"]
    check.eq(pod["containers"][0]["command"], ["/bin/maestro"])
    check.eq(pod["containers"][0]["args"], ["migrate"])
    check.eq(
        pod["containers"][0]["env"][0]["valueFrom"]["secretKeyRef"],
        {"name": "remediation-orchestrator-db", "key": "uri"},
    )
    temporal = jobs_by_component["temporal"]["spec"]["template"]["spec"]["containers"][0]
    check.eq(
        temporal["command"] + temporal.get("args", []),
        MOUNTED_COMMAND + ["temporal-prerequisites"],
    )


def test_stable_hash():
    check.eq(render(), render())


def test_yaml_sensitive_resource_names_stay_strings():
    for name in ["on", "true", "null", "1234"]:
        docs = render(["--namespace", name, "--set-string", "fullnameOverride=" + name])
        for doc in docs:
            check.eq(doc["metadata"]["namespace"], name)
            if doc["kind"] == "ServiceAccount":
                check.eq(doc["metadata"]["name"], name)
            if doc["kind"] == "Job":
                check.eq(doc["spec"]["template"]["spec"]["serviceAccountName"], name)


def test_complete_spec_changes_get_new_names():
    baseline = jobs()
    cases = [
        ("runToken=retry", ["migrate", "temporal"]),
        ("image.tag=next", ["migrate"]),
        ("adminTools.image.tag=next,adminTools.image.digest=", ["temporal"]),
        ("adminTools.image.pullPolicy=Always", ["temporal"]),
        ("database.existingSecret=changed", ["migrate"]),
        ("database.connectionStringKey=dsn", ["migrate"]),
        ("temporal.address=other:7233", ["temporal"]),
        ("temporal.namespace=other", ["temporal"]),
        ("temporal.retry.attempts=3", ["temporal"]),
    ] + [
        (setting, ["migrate", "temporal"])
        for setting in [
            "resources.requests.cpu=200m",
            "securityContext.runAsUser=20001",
            "podSecurityContext.fsGroup=20001",
            "imagePullSecrets[0].name=registry",
            "serviceAccount.annotations.identity=other",
            "podAnnotations.reason=change",
            "commonAnnotations.reason=change",
            "nodeSelector.zone=other",
            "jobs.backoffLimit=1",
        ]
    ]
    for setting, affected in cases:
        changed = jobs(["--set", setting])
        for component in affected:
            check.ne(changed[component]["metadata"]["name"], baseline[component]["metadata"]["name"], setting)


def test_image_digest_and_migration_credential():
    jobs_by_component = jobs(
        [
            "--set",
            "image.tag=",
            "--set",
            "image.digest=sha256:" + A64,
            "--set",
            "migrations.existingSecret=migration-db,migrations.connectionStringKey=dsn",
        ]
    )
    container = jobs_by_component["migrate"]["spec"]["template"]["spec"]["containers"][0]
    check.eq(container["image"], "registry.example.invalid/remediation-orchestrator@sha256:" + A64)
    check.eq(container["env"][0]["valueFrom"]["secretKeyRef"], {"name": "migration-db", "key": "dsn"})
    jobs_by_component = jobs(["--set", "adminTools.image.tag=", "--set", "adminTools.image.digest=sha256:" + B64])
    expected = "temporalio/admin-tools@sha256:" + B64
    check.eq(jobs_by_component["temporal"]["spec"]["template"]["spec"]["containers"][0]["image"], expected)
    check.eq(init(jobs_by_component["temporal"], "wait-temporal")["image"], expected)
    check.eq(jobs_by_component["migrate"], jobs()["migrate"])


def test_migration_database_tls_volumes_and_hash():
    baseline = jobs()
    rendered = jobs(["-f", fixture("database-tls")])
    pod = rendered["migrate"]["spec"]["template"]["spec"]
    check.eq(
        next_named(pod["volumes"], "database-tls"),
        {"name": "database-tls", "secret": {"secretName": "database-client-tls", "defaultMode": 288}},
    )
    check.eq(
        next_named(pod["containers"][0]["volumeMounts"], "database-tls"),
        {"name": "database-tls", "mountPath": "/database-tls", "readOnly": True},
    )
    check.ne(rendered["migrate"]["metadata"]["name"], baseline["migrate"]["metadata"]["name"])
    check.eq(rendered["temporal"], baseline["temporal"])
    check.eq(rendered, jobs(["-f", fixture("database-tls")]))
    for setting in [
        "migrations.extraVolumes[0].secret.secretName=rotated-client-tls",
        "migrations.extraVolumeMounts[0].mountPath=/database-certs",
    ]:
        changed = jobs(["-f", fixture("database-tls"), "--set", setting])
        check.ne(changed["migrate"]["metadata"]["name"], rendered["migrate"]["metadata"]["name"])
        check.eq(changed["temporal"], rendered["temporal"])


def test_invalid_migration_volume_collisions():
    tls = ["-f", fixture("database-tls")]
    for name in ["tmp", "temporal-tls"]:
        render_fail([*tls, "--set", "migrations.extraVolumes[0].name=" + name])
    for path in [
        "/tmp",
        "/tmp/",
        "/tmp/ca",
        "/temporal-tls",
        "/temporal-tls/client",
        "/bin",
        "/bin/maestro",
        "/bin/database-ready",
        "/bin/database-ready/child",
        "/database-tls/../bin/database-ready",
        "/",
        "//tmp",
        "/database-tls/../tmp",
        "relative-path",
    ]:
        render_fail([*tls, "--set", "migrations.extraVolumeMounts[0].mountPath=" + path])
    for setting in [
        "migrations.extraVolumeMounts[0].name=unknown",
        "migrations.extraVolumes[1].name=database-tls,migrations.extraVolumes[1].emptyDir.sizeLimit=1Mi",
        "migrations.extraVolumeMounts[1].name=database-tls,migrations.extraVolumeMounts[1].mountPath=/database-tls/",
    ]:
        render_fail([*tls, "--set", setting])
    for setting in [
        'migrations.extraVolumes=[{"secret":{"secretName":"db-tls"}}]',
        'migrations.extraVolumeMounts=[{"name":"db-tls"}]',
    ]:
        render_fail(["--set-json", setting])


def test_auth_interfaces():
    jobs_by_component = jobs(["-f", fixture("api-key")])
    ok(
        "apiKey mode",
        jobs_by_component["temporal"]["spec"]["template"]["spec"],
        """(.containers[0] | envmap) as $e | $e.AUTH_MODE.value == "apiKey" and $e.TEMPORAL_API_KEY.valueFrom.secretKeyRef == {"name":"temporal-api-key","key":"token"}""",
    )
    pod = jobs(["-f", fixture("mtls")])["temporal"]["spec"]["template"]["spec"]
    ok("mtls mode", pod, '(.containers[0] | envmap).AUTH_MODE.value == "mtls"')
    volume = next_named(pod["volumes"], "temporal-tls")
    check.eq(volume["secret"]["secretName"], "temporal-client")
    check.eq(len(volume["secret"]["items"]), 3)


def test_resource_names_and_secret_keys():
    # (values fixture or None, setting, rejected value)
    cases = [
        (None, "database.existingSecret", "other-ns/privileged"),
        (None, "database.connectionStringKey", "a/b"),
        (None, "migrations.existingSecret", "other-ns/privileged"),
        (None, "migrations.connectionStringKey", "a/b"),
        (None, "imagePullSecrets[0].name", "Bad_Name"),
        (None, "serviceAccount.name", "other-ns/runner"),
        ("api-key", "temporal.auth.apiKey.existingSecret", "other-ns/key"),
        ("api-key", "temporal.auth.apiKey.key", "a/b"),
        ("mtls", "temporal.auth.mtls.existingSecret", "other-ns/client"),
        ("mtls", "temporal.auth.mtls.certKey", "a/b"),
        ("mtls", "temporal.auth.mtls.keyKey", "a/b"),
        ("mtls", "temporal.auth.mtls.caKey", "a/b"),
    ]
    for fixture_name, setting, value in cases:
        # Helm reports the JSON pointer of the rejected value, e.g. /imagePullSecrets/0/name.
        path = "/" + setting.replace("[0]", ".0").replace(".", "/")
        args = ["-f", fixture(fixture_name)] if fixture_name else []
        has(
            render_fail(args + ["--set", setting + "=" + value]), "at '%s': '%s' does not match pattern" % (path, value)
        )
    jobs_by_component = jobs(
        [
            "--set",
            "database.existingSecret=db.credentials,database.connectionStringKey=dsn.v2",
            "--set",
            "imagePullSecrets[0].name=registry.credentials",
            "--set",
            "serviceAccount.create=false,serviceAccount.name=bootstrap.runner",
        ]
    )
    ok(
        "dotted names",
        jobs_by_component,
        '.migrate.spec.template.spec as $p | $p.containers[0].env[0].valueFrom.secretKeyRef == {"name":"db.credentials","key":"dsn.v2"} and $p.imagePullSecrets == [{"name":"registry.credentials"}] and $p.serviceAccountName == "bootstrap.runner"',
    )
    pod = jobs(["-f", fixture("mtls"), "--set", "temporal.auth.mtls.existingSecret=temporal.client-tls"])["temporal"][
        "spec"
    ]["template"]["spec"]
    check.eq(next_named(pod["volumes"], "temporal-tls")["secret"]["secretName"], "temporal.client-tls")


def test_disabled_temporal_job_and_disabled_migrations():
    check.eq(sorted(jobs(["--set", "temporal.job.enabled=false"]).keys()), ["migrate"])
    check.eq(sorted(jobs(["--set", "migrations.enabled=false"]).keys()), ["temporal"])
    check.eq(jobs(["--set", "temporal.job.enabled=false,migrations.enabled=false"]), {})


def test_invalid_values():
    for setting in [
        "image.repository=",
        "image.tag=",
        "image.digest=sha256:" + A64,
        "database.existingSecret=",
        "temporal.address=",
        "temporal.namespace=",
        "temporal.auth.mode=apiKey",
        "temporal.auth.mode=mtls",
        "temporal.auth.apiKey.existingSecret=token",
        "temporal.auth.mtls.caKey=ca.pem",
        "temporal.searchAttributes.mode=externallyVerified",
        "temporal.searchAttributes.externallyVerified=true",
        "temporal.job.enabled=no",
        "jobs.activeDeadlineSeconds=0",
        "temporal.retry.attempts=0",
        "temporal.retry.commandTimeout=0s",
        "serviceAccount.create=false",
        "temporal.typo=value",
        "unexpected=value",
        "adminTools.image.repository=",
        "adminTools.image.tag=next",
        "adminTools.image.digest=sha256:invalid",
    ]:
        render_fail(["--set", setting])
    for name in ["invalid-auth", "invalid-type"]:
        render_fail(["-f", fixture(name)])
    render_fail(["--set", "commonAnnotations.helm\\.sh/hook=pre-install"])


def test_obsolete_image_settings_rejected():
    for setting, key in [
        ("tools.image.repository=old-tools", "tools"),
        ("readiness.postgres.runAsUser=999", "postgres"),
        ("readiness.postgres.image.repository=old-client", "postgres"),
    ]:
        error = render_fail(["--set", setting])
        has(error, "additional properties '" + key + "' not allowed")


def test_job_name_length_boundary():
    docs = render(release="r" * 53)
    names = [d["metadata"]["name"] for d in docs if d["kind"] == "Job"]
    check.eq(len(names), 2)
    check.eq(max([len(name) for name in names]), 62)
    ok("job names valid", docs, 'all(.[] | select(.kind == "Job"); .metadata.name | test("^[a-z][-a-z0-9]*[a-z0-9]$"))')
    for doc in render(["--set-string", "fullnameOverride=" + "f" * 40]):
        if doc["kind"] == "Job":
            check.true(len(doc["metadata"]["name"]) <= 63)
            check.true(doc["metadata"]["name"].startswith("ffff"))
    ok(
        "truncation drops trailing hyphen",
        render(release="r" * 39),
        'all(.[] | select(.kind == "Job"); .metadata.name | test("^r{39}-(migrate|temporal)-[a-f0-9]{12}$"))',
    )
