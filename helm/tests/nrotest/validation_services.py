# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Run Helmfile regression checks for managed and external backing-service modes.

The validate.py entrypoint passes a shared Stack to inspect release dependencies,
rendered credentials and readiness-hook wiring across ownership combinations.
These checks assert generated state and manifests without contacting live services.
"""

import json
import sys

from nrotest.cases_common import EXTERNAL_TEMPORAL_ADDRESS, NRO_TEMPLATE, RENDER
from nrotest.helpers import read_text
from nrotest.validation_helpers import container_env, ensure, needs_of


def check_datastores(stack):
    # With no managed backing services, their releases are omitted (never
    # declared installed: false) and bootstrap keeps no needs or gates.
    external = {
        "database": {"mode": "external", "existingSecret": "shared-db-app"},
        "temporal": {"mode": "external", "address": EXTERNAL_TEMPORAL_ADDRESS},
        "telemetry": {"collector": "none"},
    }
    external_releases = stack.build_releases("ds-external", external)
    ensure(
        all(name not in external_releases for name in ["nro-db", "nro-temporal-db", "nro-temporal", "nro-collector"]),
        "external mode did not omit managed stores",
    )
    ensure(
        "needs" not in external_releases["nro-bootstrap"]
        and "hooks" not in external_releases["nro-bootstrap"]
        and needs_of(external_releases["remediation-orchestrator"]) == ["nro-bootstrap"],
        "external graph retains dependencies or gates",
    )
    dag = stack.overlay("ds-external.dag", external, ["show-dag"]).stdout
    rows = [line.split() for line in dag.splitlines()]
    rows = [row for row in rows if len(row) > 1 and row[1].endswith("/nro-bootstrap")]
    ensure(
        len(rows) == 1 and rows[0][0] == "1" and len(rows[0]) == 2,
        "external bootstrap DAG must be dependency-free group 1",
    )
    manifest = stack.overlay("ds-external", external).stdout
    docs = stack.docs(manifest)
    for kind in ["Deployment", "Job"]:
        db = [env for env in container_env(docs, kind) if env["name"] == "MAESTRO_DB_CONNECTION_STRING"]
        ensure(
            bool(db) and all(env["valueFrom"]["secretKeyRef"] == {"name": "shared-db-app", "key": "uri"} for env in db),
            "external DB secret wiring incorrect",
        )
    envs = container_env(docs)
    values = {env["name"]: env.get("value") for env in container_env(docs, "Deployment")}
    modes = [env["value"] for env in envs if env["name"] in ["NAMESPACE_MODE", "ATTRIBUTES_MODE"]]
    ensure(
        values["MAESTRO_TEMPORAL_URI"] == EXTERNAL_TEMPORAL_ADDRESS
        and values["MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS"] == "true"
        and not any("OPEN_TELEMETRY" in env["name"] for env in envs)
        and len(modes) >= 2
        and all(mode == "verify" for mode in modes),
        "external render wiring incorrect",
    )
    ensure("nro-collector" not in manifest, "external render mentions collector")
    managed = stack.releases(stack.evidence("dev.state.yaml"))
    ensure(
        sorted(name for name in managed if name not in external_releases)
        == ["nro-collector", "nro-db", "nro-temporal", "nro-temporal-db"],
        "mode switch must omit exactly four store releases",
    )
    # Mixed ownership: either the database or Temporal is external. Bootstrap
    # needs the remaining managed releases and gates only the managed database.
    for name, overlay, absent, needs, hook in [
        [
            "db-external",
            {"database": external["database"]},
            ["nro-db"],
            ["nro-temporal-db", "nro-temporal"],
            "nro-temporal-db",
        ],
        [
            "temporal-external",
            {
                "temporal": {
                    "mode": "external",
                    "address": EXTERNAL_TEMPORAL_ADDRESS,
                    "management": "manage",
                    "auth": {"mode": "apiKey", "apiKey": {"existingSecret": "t-key"}},
                }
            },
            ["nro-temporal-db", "nro-temporal"],
            ["nro-db"],
            "nro-db",
        ],
    ]:
        releases = stack.build_releases("ds-" + name, overlay)
        bootstrap = releases["nro-bootstrap"]
        ensure(
            all(item not in releases for item in absent)
            and all(item in releases for item in needs)
            and needs_of(bootstrap) == needs
            and len(bootstrap["hooks"]) == 1
            and hook in bootstrap["hooks"][0]["args"],
            name + " graph changed",
        )
        if name == "temporal-external":
            docs = stack.docs(
                stack.overlay(
                    "ds-" + name, overlay, ["-l", "name=nro-bootstrap", "-l", "name=remediation-orchestrator"] + RENDER
                ).stdout
            )
            app = [
                env["valueFrom"]["secretKeyRef"]["name"]
                for env in container_env(docs, "Deployment")
                if env["name"] == "MAESTRO_TEMPORAL_API_KEY"
            ]
            jobs = [
                env["valueFrom"]["secretKeyRef"]["name"]
                for env in container_env(docs, "Job")
                if env["name"] == "TEMPORAL_API_KEY"
            ]
            modes = [
                env["value"] for env in container_env(docs) if env["name"] in ["NAMESPACE_MODE", "ATTRIBUTES_MODE"]
            ]
            ensure(
                app == ["t-key"]
                and bool(jobs)
                and all(key == "t-key" for key in jobs)
                and len(modes) >= 2
                and all(mode == "manage" for mode in modes),
                "external Temporal key/manage wiring changed",
            )
    mtls = stack.overlay(
        "ds-temporal-mtls",
        {
            "temporal": {
                "mode": "external",
                "address": EXTERNAL_TEMPORAL_ADDRESS,
                "auth": {"mode": "mtls", "mtls": {"existingSecret": "t-cert"}},
            }
        },
        ["-l", "name=nro-bootstrap", "-l", "name=remediation-orchestrator"] + RENDER,
    ).stdout
    stack.manifest_check(
        mtls,
        '[.[] | select(.kind == "Job" or (.kind == "Deployment" and .metadata.name == "remediation-orchestrator")) | {kind, secrets: [.spec.template.spec.volumes[] | select(.name == "temporal-tls") | .secret.secretName]}] as $w | [$w[] | select(.kind == "Deployment") | .secrets[]] == ["t-cert"] and [$w[] | select(.kind == "Job") | .secrets[]] == ["t-cert"]',
        "external mTLS volumes changed",
    )
    collector = {"telemetry": {"collector": "external", "metricsEndpoint": "otel.monitoring.svc:4318"}}
    releases = stack.build_releases("ds-telemetry-external", collector)
    ensure(
        "nro-collector" not in releases and "nro-collector" not in needs_of(releases["remediation-orchestrator"]),
        "external collector retained release or need",
    )
    manifest = stack.overlay("ds-telemetry-external", collector, NRO_TEMPLATE).stdout
    stack.nro_env_check(
        manifest,
        '.MAESTRO_OPEN_TELEMETRY_METRICS_DESTINATION == "otel.monitoring.svc:4318" and (has("MAESTRO_OPEN_TELEMETRY_TRACES_DESTINATION") | not)',
        "external collector destination changed",
    )
    # Fully managed stacks: the Temporal release and bootstrap share the same
    # PostgreSQL gate for the Temporal databases.
    for environment in ["local", "dev"]:
        releases = stack.releases(stack.evidence(environment + ".state.yaml"))
        bootstrap = releases["nro-bootstrap"]
        temporal = releases["nro-temporal"]
        ensure(
            all(name in releases for name in ["nro-db", "nro-temporal-db", "nro-temporal", "nro-collector"])
            and needs_of(bootstrap) == ["nro-db", "nro-temporal-db", "nro-temporal"]
            and len(bootstrap["hooks"]) == 2
            and needs_of(temporal) == ["nro-temporal-db"]
            and len(temporal["hooks"]) == 1,
            "managed release graph changed",
        )
        gate = temporal["hooks"][0]
        ensure(
            gate["events"] == ["presync"]
            and gate["command"] == "python3"
            and gate["args"][:3] == ["-I", "../scripts", "wait-for-postgresql"]
            and gate["args"] == bootstrap["hooks"][1]["args"]
            and "nro-temporal-db-app" in gate["args"]
            and "temporal_visibility" in gate["args"]
            and "nro-collector" in needs_of(releases["remediation-orchestrator"]),
            "managed shared PostgreSQL gate or collector dependency lost",
        )
    tls = {
        "database": {"mode": "external", "existingSecret": "shared-db-app", "connectionStringKey": "dsn"},
        "bootstrap": {
            "migrations": {
                "extraVolumes": [{"name": "database-tls", "secret": {"secretName": "db-ca"}}],
                "extraVolumeMounts": [{"name": "database-tls", "mountPath": "/database-tls", "readOnly": True}],
            }
        },
    }
    manifest = stack.overlay("ds-db-tls", tls, ["-l", "name=nro-bootstrap"] + RENDER).stdout
    stack.manifest_check(
        manifest,
        '[.[] | select(.kind == "Job" and (.metadata.name | startswith("nro-bootstrap-migrate")))] as $j | ($j | length) == 1 and ([$j[0].spec.template.spec.volumes[] | select(.name == "database-tls") | .secret.secretName] == ["db-ca"]) and ([$j[0].spec.template.spec | (.initContainers // []) + .containers | .[] | .volumeMounts // [] | .[] | select(.name == "database-tls") | .mountPath] | length) >= 2 and ([$j[0].spec.template.spec | (.initContainers // []) + .containers | .[] | .env // [] | .[] | select(.name == "MAESTRO_DB_CONNECTION_STRING") | .valueFrom.secretKeyRef.key] | unique) == ["dsn"]',
        "external DB TLS or DSN key wiring changed",
    )
    stack.overlay(
        "ds-nulls",
        {"database": {"existingSecret": None}, "temporal": {"address": None}, "telemetry": {"metricsEndpoint": None}},
        ["build"],
    )
    # bootstrapJob: false skips only the Temporal prerequisite Job. The
    # migration Job and its PostgreSQL gate stay.
    no_job = {
        "temporal": {"mode": "external", "address": EXTERNAL_TEMPORAL_ADDRESS, "bootstrapJob": False},
    }
    gates = stack.build_releases("ds-no-temporal-job", no_job)["nro-bootstrap"]["hooks"]
    ensure(len(gates) == 1 and "nro-db" in gates[0]["args"], "disabled Temporal job removed PostgreSQL gate")
    manifest = stack.overlay("ds-no-temporal-job", no_job, ["-l", "name=nro-bootstrap"] + RENDER).stdout
    stack.manifest_check(
        manifest,
        '([.[] | select(.kind == "Job") | .metadata.name] | length == 1 and (.[0] | startswith("nro-bootstrap-migrate"))) and ([.[] | select(.kind == "ConfigMap" and (.metadata.name | contains("-tasks-")))] | length == 0)',
        "disabled Temporal job rendered wrong jobs",
    )
    path = stack.path("ds-no-temporal-job-chart-values.yaml")
    stack.overlay(
        "ds-no-temporal-job-values",
        no_job,
        ["-l", "name=nro-bootstrap", "write-values", "--skip-deps", "--output-file-template", path],
    )
    ensure(
        json.loads(stack.yq(".temporal.job.enabled", read_text(path))) is False,
        "Temporal job disable did not reach chart values",
    )
    external_no_job = {
        **no_job,
        "database": {"mode": "external", "existingSecret": "shared-db-app"},
    }
    manifest = stack.overlay(
        "ds-external-no-temporal-tools", external_no_job, ["-l", "name=nro-bootstrap"] + RENDER
    ).stdout
    stack.manifest_check(
        manifest,
        '[.[] | select(.kind == "Job") | .spec.template.spec.initContainers[] | select(.name == "wait-postgres") | .command] == [["/bin/database-ready"]]',
        "external PostgreSQL readiness must use the app binary",
    )
    sys.stdout.write("Helmfile backing service mode and gate checks passed\n")
