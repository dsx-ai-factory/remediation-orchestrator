# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check rendered bootstrap resources, credentials and content-derived Job names.

Loaded by test_bootstrap.py, these cases use real Helm to exercise accepted and
rejected chart values without a cluster. Readiness wiring and the inlined
Temporal script have separate case modules.
"""

import json
from nrotest.helpers import check, has, test_env
from bootstrap_fixtures import (
    A64,
    ADMIN_IMAGE,
    B64,
    fixture,
    jobs,
    next_named,
    ok,
    parse_manifests,
    render,
    render_fail,
    script_text,
    temporal_container,
)


def temporal_env(mode="verify", retention="72h", auth=()):
    """The Temporal container's env list in rendered order, for the default timing values."""
    values = [
        ("HOME", "/tmp"),
        ("MODE", mode),
        ("TEMPORAL_ADDRESS", "temporal-frontend:7233"),
        ("TEMPORAL_NAMESPACE", "remediation-orchestrator"),
        ("NAMESPACE_RETENTION", retention),
        ("TIMEOUT_SECONDS", "300"),
        ("INTERVAL_SECONDS", "3"),
        ("COMMAND_TIMEOUT_SECONDS", "20"),
        ("TEMPORAL_TLS", "true" if auth else "false"),
    ]
    return [{"name": name, "value": value} for name, value in values] + list(auth)


def test_manifest_parser_preserves_unicode_line_separators():
    value = "a\u0085b\u2028c\u2029d"
    document = {"value": value}
    check.eq(parse_manifests(json.dumps(document), test_env()), [document])


def test_job_contract():
    docs = render()
    check.eq(sorted({doc["kind"] for doc in docs}), ["Job", "ServiceAccount"])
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
    check.eq(pod["containers"][0]["command"], ["/bin/remediation-orchestrator"])
    check.eq(pod["containers"][0]["args"], ["migrate"])
    check.eq(
        pod["containers"][0]["env"][0]["valueFrom"]["secretKeyRef"],
        {"name": "remediation-orchestrator-db", "key": "uri"},
    )
    pod = jobs_by_component["temporal"]["spec"]["template"]["spec"]
    check.eq(pod.get("initContainers"), None)
    check.eq(pod["volumes"], [{"name": "tmp", "emptyDir": {}}])
    temporal = temporal_container(jobs_by_component["temporal"])
    check.eq(temporal["image"], ADMIN_IMAGE)
    check.eq(temporal["imagePullPolicy"], "IfNotPresent")
    check.eq(temporal["command"], ["/bin/sh"])
    check.eq(temporal["args"], ["-c", script_text()])
    check.eq(temporal["env"], temporal_env())
    check.eq(temporal["volumeMounts"], [{"name": "tmp", "mountPath": "/tmp"}])
    migrate = jobs_by_component["migrate"]["spec"]["template"]["spec"]["containers"][0]
    for key in ["securityContext", "resources"]:
        check.eq(temporal[key], migrate[key], key)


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
        ("temporal.management=manage", ["temporal"]),
        ("temporal.namespaceRetention=24h", ["temporal"]),
        ("temporal.commandTimeoutSeconds=10", ["temporal"]),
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
        "/bin/remediation-orchestrator",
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
    # The Temporal CLI reads TLS and the API key from TEMPORAL_* variables, so no credential reaches argv.
    api_key = {"name": "TEMPORAL_API_KEY", "valueFrom": {"secretKeyRef": {"name": "temporal-api-key", "key": "token"}}}
    certificate = [
        {"name": "TEMPORAL_TLS_CLIENT_CERT_PATH", "value": "/temporal-tls/client.crt"},
        {"name": "TEMPORAL_TLS_CLIENT_KEY_PATH", "value": "/temporal-tls/client.key"},
    ]
    ca_and_name = [
        {"name": "TEMPORAL_TLS_SERVER_CA_CERT_PATH", "value": "/temporal-tls/ca.crt"},
        {"name": "TEMPORAL_TLS_SERVER_NAME", "value": "temporal.example.invalid"},
    ]
    minimal_mtls = ["--set", "temporal.auth.mtls.caKey=,temporal.auth.mtls.serverName="]
    items = [{"key": "cert.pem", "path": "client.crt"}, {"key": "key.pem", "path": "client.key"}]
    tls_mount = {"name": "temporal-tls", "mountPath": "/temporal-tls", "readOnly": True}
    for args, auth, volume_items in [
        (["-f", fixture("api-key")], [api_key], None),
        (["-f", fixture("mtls")], certificate + ca_and_name, items + [{"key": "ca.pem", "path": "ca.crt"}]),
        (["-f", fixture("mtls"), *minimal_mtls], certificate, items),
    ]:
        job = jobs(args)["temporal"]
        container = temporal_container(job)
        check.eq(container["env"], temporal_env(auth=auth), args)
        volumes = job["spec"]["template"]["spec"]["volumes"]
        if volume_items is None:
            check.eq(volumes, [{"name": "tmp", "emptyDir": {}}])
            check.eq(container["volumeMounts"], [{"name": "tmp", "mountPath": "/tmp"}])
            continue
        check.eq(
            next_named(volumes, "temporal-tls"),
            {
                "name": "temporal-tls",
                "secret": {"secretName": "temporal-client", "defaultMode": 288, "items": volume_items},
            },
        )
        check.eq(container["volumeMounts"], [{"name": "tmp", "mountPath": "/tmp"}, tls_mount])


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
        "temporal.job.enabled=no",
        "jobs.activeDeadlineSeconds=0",
        "temporal.management=create",
        "temporal.namespaceRetention=72",
        "temporal.namespaceRetention=0h",
        "temporal.namespaceRetention=3d",
        "temporal.commandTimeoutSeconds=0",
        "temporal.commandTimeoutSeconds=1.5",
        "serviceAccount.create=false",
        "temporal.typo=value",
        "unexpected=value",
        "adminTools.image.repository=",
        "adminTools.image.tag=next",
        "adminTools.image.digest=sha256:invalid",
    ]:
        render_fail(["--set", setting])
    render_fail(["-f", fixture("invalid-auth")])
    has(
        render_fail(["-f", fixture("invalid-type")]),
        "at '/temporal/management': value must be one of 'verify', 'manage'",
    )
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
