# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run Helmfile regression checks for managed and external backing-service modes.

The validate.py entrypoint passes a shared Stack to inspect release dependencies,
rendered credentials and readiness-hook wiring across ownership combinations.
These checks assert generated state and manifests without contacting live services.
"""

import json
import sys

from nrotest.cases_common import (
    EXTERNAL_TEMPORAL_ADDRESS,
    NRO_TEMPLATE,
    RENDER,
    SCHEMA_HOOK_QUERY,
)
from nrotest.helpers import read_text
from nrotest.validation_helpers import container_env, ensure, needs_of


def dangling(releases):
    """The needs that name no release of the same state."""
    return [(name, need) for name, release in releases.items() for need in needs_of(release) if need not in releases]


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
        "external mode did not omit the managed stores",
    )
    ensure(dangling(external_releases) == [], "external graph has dangling needs")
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
    modes = [env["value"] for env in envs if env["name"] == "MODE"]
    ensure(
        values["MAESTRO_TEMPORAL_URI"] == EXTERNAL_TEMPORAL_ADDRESS
        and values["MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS"] == "true"
        and not any("OPEN_TELEMETRY" in env["name"] for env in envs)
        and modes == ["verify"],
        "external render wiring incorrect",
    )
    ensure("nro-collector" not in manifest, "external render mentions collector")
    managed = stack.releases(stack.evidence("dev.state.yaml"))
    ensure(
        sorted(name for name in managed if name not in external_releases)
        == sorted(["nro-collector", "nro-db", "nro-temporal", "nro-temporal-db"]),
        "mode switch must omit exactly the four store releases",
    )
    # Mixed ownership: either the database or Temporal is external. Bootstrap
    # needs the remaining managed releases and gates only on a managed NRO database.
    for name, overlay, absent, needs, hook in [
        [
            "db-external",
            {"database": external["database"]},
            ["nro-db"],
            ["nro-temporal"],
            None,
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
            and (
                not bootstrap.get("hooks")
                if hook is None
                else len(bootstrap["hooks"]) == 1 and hook in bootstrap["hooks"][0]["args"]
            )
            and dangling(releases) == [],
            name + " graph changed",
        )
        if name == "db-external":
            ensure(
                needs_of(releases["nro-temporal"]) == ["nro-temporal-db"],
                "db-external must keep nro-temporal after nro-temporal-db",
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
            job_env = {env["name"]: env.get("value") for env in container_env(docs, "Job")}
            ensure(
                app == ["t-key"]
                and jobs == ["t-key"]
                and job_env.get("TEMPORAL_TLS") == "true"
                and [env["value"] for env in container_env(docs) if env["name"] == "MODE"] == ["manage"],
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
    # Fully managed stacks: the Temporal database, the servers with their pre-install schema hook,
    # then bootstrap. nro-temporal gates on the Temporal databases, bootstrap on the NRO database.
    for environment in ["local", "dev"]:
        releases = stack.releases(stack.evidence(environment + ".state.yaml"))
        bootstrap = releases["nro-bootstrap"]
        temporal = releases["nro-temporal"]
        ensure(
            all(name in releases for name in ["nro-db", "nro-temporal-db", "nro-temporal", "nro-collector"])
            and needs_of(temporal) == ["nro-temporal-db"]
            and needs_of(bootstrap) == ["nro-db", "nro-temporal"]
            and "nro-bootstrap" in needs_of(releases["remediation-orchestrator"])
            and len(bootstrap["hooks"]) == 1
            and len(temporal["hooks"]) == 1
            and dangling(releases) == [],
            "managed release graph changed",
        )
        # The selector labels the README documents; Helmfile adds its own (name, chart, ...).
        ensure(
            bootstrap["labels"]["component"] == "bootstrap" and temporal["labels"]["component"] == "temporal",
            "selector labels changed",
        )
        gate = temporal["hooks"][0]
        ensure(
            gate["events"] == ["presync"]
            and gate["command"] == "python3"
            and gate["args"][:3] == ["-I", "../scripts", "wait-for-postgresql"]
            and "nro-temporal-db-app" in gate["args"]
            and "temporal_visibility" in gate["args"]
            and bootstrap["hooks"][0]["args"][:3] == ["-I", "../scripts", "wait-for-postgresql"]
            and "nro-db-app" in bootstrap["hooks"][0]["args"]
            and "nro-temporal-db-app" not in bootstrap["hooks"][0]["args"]
            and "nro-collector" in needs_of(releases["remediation-orchestrator"]),
            "managed PostgreSQL gates or collector dependency lost",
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
        '([.[] | select(.kind == "Job") | .metadata.name] | length == 1 and (.[0] | startswith("nro-bootstrap-migrate"))) and ([.[] | select(.kind == "ConfigMap")] | length == 0)',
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


def check_temporal_schema(stack):
    """nro-temporal carries the schema Job as its pre-install,pre-upgrade hook.

    These renders show what Helm receives, not that Helm runs the hooks: hook ordering,
    failure and cleanup need a cluster."""
    for environment, namespace in [["local", "remediation-orchestrator"], ["dev", "remediation-orchestrator-dev"]]:
        stack.manifest_check(
            stack.evidence(environment + ".manifests.yaml"),
            SCHEMA_HOOK_QUERY,
            environment + " install render must carry the Temporal schema hook",
            sa="default",
            ns=namespace,
            deadline="900",
        )
    # An upgrade render of the servers with bootstrap carries the same hook.
    together = ["-l", "component=temporal", "-l", "component=bootstrap", *RENDER]
    manifest = stack.helmfile(
        ["-e", "local", *together, "--args=--is-upgrade"], stdout="schema-upgrade.yaml", stderr="schema-upgrade.log"
    ).stdout
    stack.manifest_check(
        manifest, SCHEMA_HOOK_QUERY, "upgrade render must carry the Temporal schema hook", sa="default"
    )
    # The schema hook keeps its own settings: Pod annotations and security, the admin tools'
    # volumes and mounts, and a deadline from readiness.timeoutSeconds; the replica count
    # reaches every server.
    custom = {
        "readiness": {"timeoutSeconds": 1200},
        "temporal": {
            "replicas": 3,
            "values": {
                "admintools": {
                    "additionalVolumes": [{"name": "db-ca", "secret": {"secretName": "schema-ca"}}],
                    "additionalVolumeMounts": [{"name": "db-ca", "mountPath": "/etc/ca"}],
                },
                "schema": {
                    "podAnnotations": {"example.org/keep": "yes"},
                    "jobAnnotations": {"example.org/job": "yes"},
                    "securityContext": {"runAsUser": 3000},
                    "containerSecurityContext": {"runAsNonRoot": True},
                },
                "server": {"frontend": {"additionalEnv": [{"name": "FRONTEND_ONLY", "value": "1"}]}},
            },
        },
    }
    manifest = stack.overlay("schema-custom", custom, together, environment="local").stdout
    stack.manifest_check(
        manifest,
        SCHEMA_HOOK_QUERY,
        "custom render must carry the Temporal schema hook",
        sa="default",
        replicas="3",
        deadline="1200",
    )
    stack.manifest_check(
        manifest,
        """
        first(.[] | select(.kind == "Job" and .metadata.name == "nro-temporal-schema")) as $job
        | $job.spec.template as $schema
        | first(.[] | select(.kind == "Deployment" and .metadata.name == "nro-temporal-frontend")) as $frontend
        | $job.metadata.annotations["example.org/job"] == "yes"
        and $schema.metadata.annotations["example.org/keep"] == "yes"
        and $schema.spec.securityContext == {runAsUser: 3000}
        and [$schema.spec.volumes[] | select(.name == "db-ca") | .secret.secretName] == ["schema-ca"]
        and ($schema.spec.initContainers | all(.securityContext == {runAsNonRoot: true}))
        and ($schema.spec.initContainers | all([.volumeMounts[] | select(.name == "db-ca") | .mountPath] == ["/etc/ca"]))
        and ([$frontend.spec.template.spec.containers[0].env[].name] | index("FRONTEND_ONLY") != null)
        """,
        "the Temporal schema hook must keep its own settings",
    )
    stack.manifest_check(
        stack.evidence("ds-external.yaml"),
        '[.[] | select(.metadata.name // "" | startswith("nro-temporal")) | .kind + "/" + .metadata.name] == []'
        ' and [.[] | select((.metadata.annotations // {})["helm.sh/hook"] // "" | test("pre-install|pre-upgrade"))] == []',
        "external Temporal must render no Temporal resources or pre hooks",
    )
    # Frontend and web ingress, the internal frontend and a created ServiceAccount together:
    # the servers render both ingress resources and the internal frontend; the chart renders
    # the account as one pre-install,pre-upgrade hook, ordered before the schema Job that,
    # like the servers, runs as it.
    combined = {
        "temporal": {
            "web": True,
            "values": {
                "serviceAccount": {
                    "create": True,
                    "name": "temporal-runner",
                    "extraAnnotations": {"example.org/owner": "nro"},
                },
                "server": {
                    "frontend": {"ingress": {"enabled": True, "hosts": ["frontend.example.org"]}},
                    "internal-frontend": {"enabled": True},
                },
                "web": {"ingress": {"enabled": True, "hosts": ["web.example.org"]}},
            },
        }
    }
    manifest = stack.overlay("schema-combined", combined, together, environment="local").stdout
    stack.manifest_check(
        manifest,
        SCHEMA_HOOK_QUERY
        + """
  and ([.[] | select(.kind == "Ingress") | .metadata.name] as $ingress
    | ($ingress | length) == 2 and ($ingress | all(startswith("nro-temporal"))))
  and ([.[] | select(.kind == "Deployment") | .metadata.name] | index("nro-temporal-internal-frontend") != null)
  and ([.[] | select(.kind == "ServiceAccount" and (.metadata.name | startswith("nro-bootstrap") | not))] as $accounts
    | ($accounts | map(.metadata.name)) == [$sa]
    and ($accounts[0] | hooks) == ["pre-install", "pre-upgrade"]
    and ($accounts[0] | weight) < ($job | weight)
    and $accounts[0].metadata.annotations["example.org/owner"] == "nro"
    and ($accounts[0].metadata.annotations | has("helm.sh/resource-policy") | not))
""",
        "combined ingress, internal frontend and created ServiceAccount render changed",
        sa="temporal-runner",
        servers="5",
    )
    # The documented partial destroys: the bootstrap selection removes nro-bootstrap only and
    # leaves the servers; the application selection touches nothing else. This checks the
    # selection, not a live uninstall.
    for selector, expected in [
        ["component=bootstrap", ["nro-bootstrap"]],
        ["component=remediation-orchestrator", ["remediation-orchestrator"]],
    ]:
        listed = stack.overlay(
            "destroy-selection-" + selector.split("=")[1],
            combined,
            ["-l", selector, "list", "--output", "json"],
            environment="local",
        ).stdout
        ensure(
            sorted(release["name"] for release in json.loads(listed)) == expected,
            selector + " selects the wrong releases for a partial destroy",
        )

    # nro-temporal gates on its database only with a created account too (check_datastores
    # covers the default graph).
    releases = stack.build_releases("schema-combined-graph", combined)
    ensure(
        [hook["args"][2] for hook in releases["nro-temporal"]["hooks"]] == ["wait-for-postgresql"],
        "schema-combined-graph: nro-temporal must run only the wait-for-postgresql gate",
    )
    # Helm waits 60 seconds past the schema hook's deadline for nro-temporal only; the hook keeps
    # readiness.timeoutSeconds and every other release keeps helmDefaults.timeout. Checked at the
    # default (the local build and render) and at the smallest readiness.timeoutSeconds and
    # bootstrap.readiness.timeoutSeconds the cross-key deadline rules accept, where nro-bootstrap
    # must render too.
    minimum = {
        "readiness": {"timeoutSeconds": 72},
        "bootstrap": {"jobs": {"activeDeadlineSeconds": 71}, "readiness": {"timeoutSeconds": 10}},
    }
    for name, built, deadline in [
        ["local", stack.evidence("local.state.yaml"), 900],
        ["timeout-minimum", stack.overlay("timeout-minimum.state", minimum, ["build"], environment="local").stdout, 72],
    ]:
        state = stack.state(built)
        releases = {release["name"]: release for release in state["releases"]}
        ensure(
            state["helmDefaults"]["timeout"] == deadline
            and releases["nro-temporal"].get("timeout") == deadline + 60
            and [release for release in releases if release != "nro-temporal" and "timeout" in releases[release]] == [],
            name + ": nro-temporal must wait readiness.timeoutSeconds + 60 and every other release the default",
        )
    manifest = stack.overlay(
        "timeout-minimum",
        minimum,
        ["-l", "name=nro-temporal", "-l", "name=nro-bootstrap", *RENDER],
        environment="local",
    ).stdout
    stack.manifest_check(
        manifest,
        SCHEMA_HOOK_QUERY
        + """
  and [.[] | select(.kind == "Job" and (.metadata.name | startswith("nro-bootstrap-temporal-")))
    | .spec.template.spec.containers[].env[]? | select(.name == "TIMEOUT_SECONDS") | .value] == ["10"]
""",
        "timeout-minimum: the schema hook deadline must stay readiness.timeoutSeconds and nro-bootstrap must render"
        " its Temporal Job at the minimum bootstrap.readiness.timeoutSeconds",
        sa="default",
        deadline="72",
    )
    sys.stdout.write("Temporal schema hook render checks passed\n")
