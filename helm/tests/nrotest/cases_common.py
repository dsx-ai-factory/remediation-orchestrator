# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Define shared literal payloads and Helmfile selectors for regression tests.

The case catalogs and validation runners reuse these constants so expected
diagnostics, image references and command selections stay consistent.
"""

MIGRATION_ERROR = "remediation-orchestrator.database.migrateOnStartup is not supported by the Helmfile stack"
EXTERNAL_TEMPORAL_ADDRESS = "temporal-frontend.shared.svc:7233"
DIGEST = "sha256:" + "c" * 64
# Hostile image strings, escaped for embedding inside a JSON string literal.
# The Go template actions must be rejected as text, never evaluated.
EXEC_IMAGE_PAYLOAD = 'IMG{{ exec \\"/bin/sh\\" (list \\"-c\\" \\"id\\") }}'
ENV_IMAGE_PAYLOAD = 'IMG{{\\"HOME\\"|env}}:tag'
# JSON member fragments (no enclosing braces) spliced into larger payloads.
EMPTY_DEX_SETTINGS = '"dex":{"backendUrl":"","existingSecret":"","grpcAddress":""}'
DISABLED_EXPOSURE = '"ingress":{"enabled":false},"httpRoute":{"enabled":false}'
PROXY_TRUST_VALUES = '"remediation-orchestrator":{"networkPolicy":{"enabled":true,"ingressPeers":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"edge"}}}]},"ingress":{"enabled":false},"httpRoute":{"enabled":false}}'
MIRROR = "registry.example.org:5000/mirror"
IMAGES_QUERY = '[.[] | select(.kind == "Deployment" or .kind == "Job" or .kind == "StatefulSet") | .metadata.name as $pod | .spec.template.spec | (.initContainers // []) + .containers | .[] | {pod: $pod, name, image}]'
RENDER = ["template", "--skip-deps", "--skip-refresh"]
NRO_TEMPLATE = ["-l", "name=remediation-orchestrator", *RENDER]
POSTGRES_IMAGE_OVERRIDE_VALUES = '{"postgresql":{"values":{"cluster":{"imageName":"other/postgresql:17"}}}}'
EXTERNAL_POSTGRES_VALUES = (
    '{"database":{"mode":"external","existingSecret":"shared-db-app"},"temporal":{"mode":"external","address":"'
    + EXTERNAL_TEMPORAL_ADDRESS
    + '"},"postgresql":{"values":{"backups":{"enabled":true}}}}'
)
TEMPORAL_SERVER_DIGEST_VALUES = '{"upstreamImages":{"temporalServer":"temporalio/server@' + DIGEST + '"}}'
# The Temporal render contract of chart 1.7.0, over the slurped documents of a render that
# includes nro-temporal, possibly with other releases (the nro-bootstrap Jobs, the NRO test
# Pod): only objects named nro-temporal* but not nro-temporal-db* count. Named arguments, all
# jq strings: $sa the ServiceAccount the servers and the schema Job run as; optional $servers
# the number of server Deployments (4, or 5 with the internal frontend); optional $replicas
# each server's replica count (1); optional $ns the namespace (remediation-orchestrator, the
# local environment's); optional $deadline readiness.timeoutSeconds (900). The release
# renders exactly one Job, nro-temporal-schema: a pre-install,pre-upgrade hook, deleted on
# success, kept on failure and bounded by the deadline, whose init containers migrate the
# stores of databases temporal and temporal_visibility in nro-temporal-db, each with exactly
# one entry for each wired SQL_* variable (a duplicate would override the wiring) and the
# password from Secret nro-temporal-db-app, and no create-*-store container (CNPG creates the
# databases). The only Pod is a Helm test hook. The servers are ordinary resources with TCP
# readiness on rpc (the worker has none), and the server configuration is a template that
# reads the store password from the environment. Hook annotations compare as sets; queries
# that extend this one may use hooks, weight, $job, $pod and $migrations (the Job's init
# containers that set SQL_DATABASE).
SCHEMA_HOOK_QUERY = """
  def annotation_set($key): (.metadata.annotations // {})[$key] // "" | split(",") | map(gsub("^\\\\s+|\\\\s+$"; "")) | map(select(. != "")) | unique;
  def hooks: annotation_set("helm.sh/hook");
  def weight: (.metadata.annotations // {})["helm.sh/hook-weight"] // "0" | tonumber;
  def temporal: .metadata.name // "" | startswith("nro-temporal") and (startswith("nro-temporal-db") | not);
  def var($name): [.env[]? | select(.name == $name)] | if length == 1 then .[0] else null end;
  ($ARGS.named.ns // "remediation-orchestrator") as $ns
  | (($ARGS.named.deadline // "900") | tonumber) as $deadline
  | {"temporal": "temporal", "temporal_visibility": "visibility"} as $schemaDirs
  | [.[] | select(. != null) | select(temporal)] as $t
  | [$t[] | select(.kind == "Job")] as $jobs
  | $jobs[0] as $job
  | $job.spec.template.spec as $pod
  | [$pod.initContainers[]? | select(var("SQL_DATABASE") != null)] as $migrations
  | [$t[] | select(.kind == "Pod")] as $pods
  | [$t[] | select(.kind == "Deployment" and .metadata.name != "nro-temporal-web")] as $servers
  | first($t[] | select(.kind == "ConfigMap" and .metadata.name == "nro-temporal-config")).data["config_template.yaml"] as $config
  | ($jobs | length) == 1
  and $job.metadata.name == "nro-temporal-schema"
  and ($job | hooks) == ["pre-install", "pre-upgrade"]
  and ($job | annotation_set("helm.sh/hook-delete-policy")) == ["before-hook-creation", "hook-succeeded"]
  and $job.spec.backoffLimit == 3
  and $job.spec.activeDeadlineSeconds == $deadline
  and $pod.serviceAccountName == $sa
  and ([$migrations[] | var("SQL_DATABASE").value] | sort) == ["temporal", "temporal_visibility"]
  and ([$migrations[]
    | $schemaDirs[var("SQL_DATABASE").value] as $dir
    | (.args[0] | contains("setup-schema -v 0.0 && temporal-sql-tool update-schema --schema-dir /etc/temporal/schema/postgresql/v12/" + $dir + "/versioned"))
      and var("SQL_PLUGIN").value == "postgres12_pgx"
      and var("SQL_HOST").value == "nro-temporal-db-rw." + $ns + ".svc"
      and var("SQL_PORT").value == "5432"
      and var("SQL_USER").value == "temporal"
      and var("SQL_PASSWORD").valueFrom.secretKeyRef == {name: "nro-temporal-db-app", key: "password"}] | all)
  and ($pods | length) == 1 and ($pods[0] | hooks) == ["test"]
  and ($servers | length) == (($ARGS.named.servers // "4") | tonumber)
  and ($servers | all(hooks == []))
  and ($servers | all(.spec.replicas == (($ARGS.named.replicas // "1") | tonumber)))
  and ($servers | all(.spec.template.spec.serviceAccountName == $sa))
  and ($servers | all(.spec.template.spec.containers[0].readinessProbe as $probe
    | if .metadata.name == "nro-temporal-worker" then $probe == null else $probe.tcpSocket.port == "rpc" end))
  and ($config | contains("# enable-template"))
  and ($config | contains("pluginName: postgres12_pgx"))
  and ($config | contains("connectAddr: nro-temporal-db-rw." + $ns + ".svc:5432"))
  and ($config | contains("{{ env \\"TEMPORAL_DEFAULT_STORE_PASSWORD\\" | quote }}"))
"""
