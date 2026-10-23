# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Catalog Helmfile state-schema, value-ownership and authentication rejection cases.

The state validation runner consumes the overlays, state-file scenarios and
injection payloads with their expected errors and command selections.
Keeping these declarative fixtures separate makes the rejection matrix readable
without the runner's process and evidence handling.
"""

from .cases_common import (
    DIGEST,
    DISABLED_EXPOSURE,
    EMPTY_DEX_SETTINGS,
    MIGRATION_ERROR,
    NRO_TEMPLATE,
    PROXY_TRUST_VALUES,
    RENDER,
    TEMPORAL_SERVER_DIGEST_VALUES,
)

# Rows: name, expected error, overlay payload. check_rejections runs each with `build`.
STATE_REJECTIONS = [
    [
        "placeholder-nested",
        "auth.dex.existingSecret still holds a REPLACE_ME placeholder",
        '{"auth":{"dex":{"existingSecret":"REPLACE_ME-do-not-echo"}}}',
    ],
    [
        "placeholder-list",
        "auth.siteAdminGroups[0] still holds a REPLACE_ME placeholder",
        '{"auth":{"siteAdminGroups":["REPLACE_ME_GROUP"]}}',
    ],
    [
        "placeholder-passthrough",
        "remediation-orchestrator.ingress.host still holds a REPLACE_ME placeholder",
        '{"remediation-orchestrator":{"ingress":{"host":"REPLACE_ME.example.org"}}}',
    ],
    [
        "boolean-cnpg-install",
        "state: at '/cnpg/install': got string, want boolean (helmfile/state.schema.json)",
        '{"cnpg":{"install":"false"}}',
    ],
    [
        "boolean-cnpg-install-number",
        "state: at '/cnpg/install': got number, want boolean (helmfile/state.schema.json)",
        '{"cnpg":{"install":0}}',
    ],
    [
        "boolean-temporal-web",
        "state: at '/temporal/web': got string, want boolean (helmfile/state.schema.json)",
        '{"temporal":{"web":"false"}}',
    ],
    [
        "boolean-temporal-bootstrap-job",
        "state: at '/temporal/bootstrapJob': got string, want boolean (helmfile/state.schema.json)",
        '{"temporal":{"bootstrapJob":"false"}}',
    ],
    [
        "boolean-allow-unauthenticated",
        "state: at '/development/allowUnauthenticated': got string, want boolean",
        '{"development":{"allowUnauthenticated":"false"}}',
    ],
    [
        "boolean-allow-insecure-http",
        "state: at '/development/allowInsecureHttp': got string, want boolean",
        '{"development":{"allowInsecureHttp":"false"}}',
    ],
    [
        "owned-image",
        "Set image at the top level, not under remediation-orchestrator: the NVIDIA Remediation Orchestrator and database migration job must use the same image.",
        '{"remediation-orchestrator":{"image":{"repository":"different","tag":"latest"}}}',
    ],
    [
        "owned-image-empty",
        "Set image at the top level",
        '{"remediation-orchestrator":{"image":{}}}',
    ],
    [
        "owned-image-null",
        "Set image at the top level",
        '{"remediation-orchestrator":{"image":null}}',
    ],
    [
        "owned-pull-secrets",
        "Set imagePullSecrets at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"imagePullSecrets":[{"name":"other"}]}}',
    ],
    [
        "owned-environment-id",
        "Set environmentId at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"environmentId":"other"}}',
    ],
    [
        "owned-public-url",
        "Set publicUrl at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"publicUrl":"https://other.example.org"}}',
    ],
    [
        "owned-telemetry",
        "Set telemetry at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"telemetry":{"metricsEndpoint":"collector.example.invalid:4318"}}}',
    ],
    [
        "owned-config",
        "Set config at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"config":{"extraToml":"datacenter = \\"other\\""}}}',
    ],
    [
        "owned-auth",
        "Set auth at the top level, not under remediation-orchestrator: authentication and development settings must pass environment validation.",
        '{"remediation-orchestrator":{"auth":{"mode":"developmentNone"}}}',
    ],
    [
        "owned-auth-empty",
        "Set auth at the top level",
        '{"remediation-orchestrator":{"auth":{}}}',
    ],
    [
        "owned-auth-null",
        "Set auth at the top level",
        '{"remediation-orchestrator":{"auth":null}}',
    ],
    [
        "owned-development",
        "Set development at the top level",
        '{"remediation-orchestrator":{"development":{"allowUnauthenticated":true,"allowInsecureHttp":true}}}',
    ],
    [
        "owned-development-null",
        "Set development at the top level",
        '{"remediation-orchestrator":{"development":null}}',
    ],
    [
        "owned-extensions",
        "remediation-orchestrator.extensions is reserved for the Helmfile extension loader, which this stack does not include",
        '{"remediation-orchestrator":{"extensions":{}}}',
    ],
    [
        "owned-migrate",
        MIGRATION_ERROR,
        '{"remediation-orchestrator":{"database":{"migrateOnStartup":false}}}',
    ],
    [
        "owned-migrate-null",
        MIGRATION_ERROR,
        '{"remediation-orchestrator":{"database":{"migrateOnStartup":null}}}',
    ],
    [
        "owned-db-secret",
        "Set database.existingSecret at the top level, not under remediation-orchestrator: the bootstrap Jobs prepare the database and Temporal namespace that the top-level settings name",
        '{"remediation-orchestrator":{"database":{"existingSecret":"database-b"}}}',
    ],
    [
        "owned-db-key",
        "Set database.connectionStringKey at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"database":{"connectionStringKey":"dsn"}}}',
    ],
    [
        "owned-temporal-address",
        "Set temporal.address at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"temporal":{"address":"temporal-b.example.invalid:7233"}}}',
    ],
    [
        "owned-temporal-namespace",
        "Set temporal.namespace at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"temporal":{"namespace":"namespace-b"}}}',
    ],
    [
        "owned-temporal-auth",
        "Set temporal.auth at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"temporal":{"auth":{"mode":"apiKey","apiKey":{"existingSecret":"t-key"}}}}}',
    ],
    [
        "owned-temporal-auth-null",
        "Set temporal.auth at the top level, not under remediation-orchestrator",
        '{"remediation-orchestrator":{"temporal":{"auth":null}}}',
    ],
    [
        "owned-temporal-null",
        "state: at '/remediation-orchestrator/temporal': got null, want object (helmfile/state.schema.json)",
        '{"remediation-orchestrator":{"temporal":null}}',
    ],
    [
        "owned-database-list",
        "state: at '/remediation-orchestrator/database': got array, want object (helmfile/state.schema.json)",
        '{"remediation-orchestrator":{"database":["database-b"]}}',
    ],
    [
        "owned-ui-proxy-scalar",
        "state: at '/remediation-orchestrator/temporal/uiProxy': got boolean, want object (helmfile/state.schema.json)",
        '{"remediation-orchestrator":{"temporal":{"uiProxy":true}}}',
    ],
    [
        "shape-auth",
        "state: at '/auth': got string, want object (helmfile/state.schema.json)",
        '{"auth":"dex"}',
    ],
    [
        "shape-development",
        "state: at '/development': got boolean, want object",
        '{"development":false}',
    ],
    [
        "shape-cnpg",
        "state: at '/cnpg': got boolean, want object",
        '{"cnpg":true}',
    ],
    [
        "shape-readiness",
        "state: at '/readiness': got number, want object",
        '{"readiness":600}',
    ],
    [
        "shape-postgresql",
        "state: at '/postgresql': got string, want object",
        '{"postgresql":"big"}',
    ],
    [
        "shape-migrations",
        "state: at '/bootstrap/migrations': got string, want object",
        '{"bootstrap":{"migrations":"x"}}',
    ],
    [
        "shape-cnpg-instal",
        "state: at '/cnpg': additional properties 'instal' not allowed; the keys are expectedImage, install, operatorDeployment, operatorNamespace and values (helmfile/state.schema.json)",
        '{"cnpg":{"instal":true}}',
    ],
    [
        "shape-cnpg-deployment",
        "state: at '/cnpg/operatorDeployment': got number, want string",
        '{"cnpg":{"operatorDeployment":42}}',
    ],
    [
        "shape-pg-instance",
        "state: at '/postgresql': additional properties 'instance' not allowed; the keys are image, instances, storage and values",
        '{"postgresql":{"instance":3}}',
    ],
    [
        "shape-history-shard",
        "state: at '/temporal': additional properties 'historyShard' not allowed; the keys are address, auth, bootstrapJob, historyShards",
        '{"temporal":{"historyShard":512}}',
    ],
    [
        "shape-retired-key",
        "state: at '/bootstrap': additional properties 'adminTools' not allowed; the keys are jobs, migrations, readiness and runToken",
        '{"bootstrap":{"adminTools":{"image":{"repository":"registry.example.invalid/temporal/admin-tools"}}}}',
    ],
    [
        "shape-retired-tools",
        "state: at '/bootstrap': additional properties 'tools' not allowed; the keys are jobs, migrations, readiness and runToken",
        '{"bootstrap":{"tools":{"image":{"repository":"registry.example.invalid/old-tools"}}}}',
    ],
    [
        "shape-history-shards-zero",
        "state: at '/temporal/historyShards': minimum: got 0, want 1",
        '{"temporal":{"historyShards":0}}',
    ],
    [
        "shape-replicas-zero",
        "state: at '/temporal/replicas': minimum: got 0, want 1",
        '{"temporal":{"replicas":0}}',
    ],
    [
        "shape-timeout-zero",
        "state: at '/readiness/timeoutSeconds': minimum: got 0, want 1",
        '{"readiness":{"timeoutSeconds":0}}',
    ],
    [
        "shape-timeout-word",
        "state: at '/readiness/timeoutSeconds': got string, want integer",
        '{"readiness":{"timeoutSeconds":"abc"}}',
    ],
    [
        "shape-timeout-quoted-zero",
        "state: at '/readiness/timeoutSeconds': got string, want integer",
        '{"readiness":{"timeoutSeconds":"0"}}',
    ],
    [
        "shape-instances-zero",
        "state: at '/postgresql/instances': minimum: got 0, want 1",
        '{"postgresql":{"instances":0}}',
    ],
    [
        "shape-instances-word",
        "state: at '/postgresql/instances': got string, want integer",
        '{"postgresql":{"instances":"abc"}}',
    ],
    [
        "shape-instances-quoted-zero",
        "state: at '/postgresql/instances': got string, want integer",
        '{"postgresql":{"instances":"0"}}',
    ],
    [
        "shape-instances-max",
        "state: at '/postgresql/instances': maximum: got 10, want 9",
        '{"postgresql":{"instances":10}}',
    ],
    [
        "shape-bootstrap-readiness-min",
        "state: at '/bootstrap/readiness/timeoutSeconds': minimum: got 9, want 10",
        '{"bootstrap":{"readiness":{"timeoutSeconds":9}}}',
    ],
]

# check_rejections also builds these two payloads: each passes `build` and fails only when the chart renders.
AUTH_TELEPORT_APP_NAME_VALUES = (
    '{"auth":{"mode":"teleport",'
    + EMPTY_DEX_SETTINGS
    + ',"teleport":{"issuer":"teleport.example.org"}},'
    + PROXY_TRUST_VALUES
    + "}"
)
AUTH_CHART_KEY_VALUES = '{"auth":{"teleport":"nro"}}'

# Rows: name, expected error, overlay payload, then the Helmfile command.
REJECT_OVERLAYS = [
    [
        "owned-identity-divergent",
        "Set database.existingSecret at the top level",
        '{"database":{"mode":"external","existingSecret":"database-a"},"temporal":{"mode":"external","address":"temporal-a.example.invalid:7233","namespace":"namespace-a","web":false},"telemetry":{"collector":"none"},\n"remediation-orchestrator":{"database":{"existingSecret":"database-b"},"temporal":{"address":"temporal-b.example.invalid:7233","namespace":"namespace-b"}}}',
        "build",
    ],
    [
        "auth-oidcProxy-open",
        "auth.mode=oidcProxy requires networkPolicy.enabled: true",
        '{"auth":{"mode":"oidcProxy",' + EMPTY_DEX_SETTINGS + "}}",
        *NRO_TEMPLATE,
    ],
    [
        "auth-oidcProxy-open-peer",
        "networkPolicy.ingressPeers[0] admits every source (an empty namespaceSelector); auth.mode=oidcProxy requires each peer to select only the pods of the proxy",
        '{"auth":{"mode":"oidcProxy",'
        + EMPTY_DEX_SETTINGS
        + '},"remediation-orchestrator":{"networkPolicy":{"enabled":true,"ingressPeers":[{"namespaceSelector":{}}]},'
        + DISABLED_EXPOSURE
        + "}}",
        *NRO_TEMPLATE,
    ],
    [
        "auth-oidcProxy-every-namespace",
        "networkPolicy.ingressPeers[0] selects pods in every namespace (an empty namespaceSelector); auth.mode=oidcProxy requires each peer to select only the pods of the proxy",
        '{"auth":{"mode":"oidcProxy",'
        + EMPTY_DEX_SETTINGS
        + '},"remediation-orchestrator":{"networkPolicy":{"enabled":true,"ingressPeers":[{"namespaceSelector":{},"podSelector":{"matchLabels":{"app":"edge"}}}]},'
        + DISABLED_EXPOSURE
        + "}}",
        *NRO_TEMPLATE,
    ],
    [
        "auth-nvproxy-node-port",
        "auth.mode=nvproxy requires service.type=ClusterIP: a NodePort or LoadBalancer Service is a second path to the pod that bypasses the proxy",
        '{"auth":{"mode":"nvproxy",'
        + EMPTY_DEX_SETTINGS
        + '},"remediation-orchestrator":{"networkPolicy":{"enabled":true,"ingressPeers":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"edge"}}}]},'
        + DISABLED_EXPOSURE
        + ',"service":{"type":"NodePort"}}}',
        *NRO_TEMPLATE,
    ],
    [
        "auth-oidcProxy-dex",
        "auth.dex.issuerUrl, backendUrl, existingSecret and grpcAddress must be empty when auth.mode=oidcProxy: only auth.mode=dex reads them",
        '{"auth":{"mode":"oidcProxy"},' + PROXY_TRUST_VALUES + "}",
        *NRO_TEMPLATE,
    ],
    [
        "auth-teleport-app-name",
        "auth.mode=teleport requires auth.teleport.appName",
        AUTH_TELEPORT_APP_NAME_VALUES,
        *NRO_TEMPLATE,
    ],
    [
        "auth-chart-key",
        "at '/auth/teleport': got string, want object",
        AUTH_CHART_KEY_VALUES,
        *NRO_TEMPLATE,
    ],
    [
        "postgres-managed-digest",
        "postgresql.image must include a PostgreSQL version tag",
        '{"postgresql":{"image":"ghcr.io/cloudnative-pg/postgresql@' + DIGEST + '"}}',
        "build",
    ],
    [
        "postgres-temporal-managed-digest",
        "postgresql.image must include a PostgreSQL version tag",
        '{"database":{"mode":"external","existingSecret":"shared-db-app"},"postgresql":{"image":"ghcr.io/cloudnative-pg/postgresql@'
        + DIGEST
        + '"}}',
        "build",
    ],
    [
        "pt-images-server-digest-temporal",
        "upstreamImages.temporalServer must be repository:tag (registry ports are supported; the managed Temporal chart takes no digest)",
        TEMPORAL_SERVER_DIGEST_VALUES,
        "-l",
        "name=nro-temporal",
        *RENDER,
    ],
]

# Rows: name, expected error, environment, then one Helmfile flag and its value, run before `build`.
# "dev" adds the dev state file; "dev-alone" is `-e dev` with only the row's state file.
# A --state-values-file value names a fixture that check_rejections writes or resolves.
REJECT_STATES = [
    [
        "unknown-top-level-key",
        "state: at '/': additional properties 'telemtry' not allowed; the keys are auth, bootstrap, cnpg",
        "local",
        "--state-values-set",
        "telemtry.collector=none",
    ],
    [
        "top-level-extensions",
        "state: at '/': additional properties 'extensions' not allowed",
        "local",
        "--state-values-set",
        "extensions.x.enabled=true",
    ],
    [
        "example-placeholder",
        "image.repository still holds a REPLACE_ME placeholder from the example state file",
        "dev-alone",
        "--state-values-file",
        "dev.example.yaml",
    ],
    [
        "storage-class-placeholder",
        "storageClass still holds a REPLACE_ME placeholder from the example state file; replace it with this deployment's value",
        "dev-alone",
        "--state-values-file",
        "storage-placeholder.yaml",
    ],
    [
        "boolean-cnpg-install-yaml",
        "state: at '/cnpg/install': got string, want boolean",
        "local",
        "--state-values-file",
        "boolean-cnpg-install.yaml",
    ],
    [
        "owned-image-cli",
        "Set image at the top level",
        "local",
        "--state-values-set",
        "remediation-orchestrator.image.tag=different",
    ],
    [
        "owned-migrate-cli",
        MIGRATION_ERROR,
        "local",
        "--state-values-set",
        "remediation-orchestrator.database.migrateOnStartup=true",
    ],
    [
        "owned-auth-cli",
        "Set auth at the top level",
        "local",
        "--state-values-set",
        "remediation-orchestrator.auth.mode=developmentNone",
    ],
    [
        "owned-development-cli",
        "Set development at the top level",
        "dev",
        "--state-values-set",
        "remediation-orchestrator.development.allowInsecureHttp=true",
    ],
    [
        "owned-identity-cli",
        "Set temporal.namespace at the top level",
        "dev",
        "--state-values-set",
        "remediation-orchestrator.temporal.namespace=namespace-b",
    ],
    [
        "unauthenticated-dev",
        "auth.mode=developmentNone and development.allowUnauthenticated: true are accepted only with -e local (got auth.mode=developmentNone, development.allowUnauthenticated=false); for -e dev set auth.mode to dex, nvproxy, teleport or oidcProxy and development.allowUnauthenticated to false",
        "dev",
        "--state-values-set",
        "auth.mode=developmentNone",
    ],
    [
        "unauthenticated-flag-dev",
        "auth.mode=developmentNone and development.allowUnauthenticated: true are accepted only with -e local (got auth.mode=dex, development.allowUnauthenticated=true)",
        "dev",
        "--state-values-set",
        "development.allowUnauthenticated=true",
    ],
    [
        "public-url",
        "publicUrl is required: the browser-facing origin as scheme://host[:port], for example https://nro.example.org",
        "dev",
        "--state-values-set",
        "publicUrl=",
    ],
    [
        "insecure-http-dev",
        "development.allowInsecureHttp is permitted only in local",
        "dev",
        "--state-values-set",
        "development.allowInsecureHttp=true",
    ],
    [
        "auth-mode-unknown",
        "state: at '/auth/mode': value must be one of 'dex', 'developmentNone', 'nvproxy', 'teleport', 'oidcProxy'",
        "dev",
        "--state-values-set",
        "auth.mode=oidc",
    ],
    [
        "shape-nan",
        "state: at '/postgresql/values/cluster/foo': NaN is not a JSON number",
        "dev",
        "--state-values-file",
        "shape-nan.yaml",
    ],
    [
        "shape-inf",
        "state: at '/temporal/replicas': -Inf is not a JSON number",
        "dev",
        "--state-values-file",
        "shape-inf.yaml",
    ],
    [
        "operator-namespace-format",
        'cnpg.operatorNamespace must be a lowercase DNS label of at most 63 characters (got "Bad_NS")',
        "dev",
        "--state-values-set",
        "cnpg.operatorNamespace=Bad_NS",
    ],
    [
        "readiness-deadline",
        "readiness.timeoutSeconds (500) must be greater than bootstrap.jobs.activeDeadlineSeconds (600)",
        "dev",
        "--state-values-set",
        "readiness.timeoutSeconds=500",
    ],
    [
        "readiness-deadline-equal",
        "readiness.timeoutSeconds (600) must be greater than bootstrap.jobs.activeDeadlineSeconds (600)",
        "dev",
        "--state-values-set",
        "readiness.timeoutSeconds=600",
    ],
    [
        "bootstrap-deadline",
        "bootstrap.readiness.timeoutSeconds plus 60 seconds for the migration must be less than bootstrap.jobs.activeDeadlineSeconds (540 + 60 >= 600)",
        "dev",
        "--state-values-set",
        "bootstrap.readiness.timeoutSeconds=540",
    ],
]

# Rows: name, schema path of the integer field, state file text. Each string
# smuggles YAML structure; the schema must reject it before any template sees it.
INJECTION_CASES = [
    [
        "timeout",
        "readiness/timeoutSeconds",
        'readiness: {timeoutSeconds: "900\\n  kubeContext: some-prod-context\\n  args: [--post-renderer, /bin/echo]"}',
    ],
    [
        "instances",
        "postgresql/instances",
        'postgresql: {instances: "1\\nmode: recovery\\nrecovery: {method: backup, backupName: injected}"}',
    ],
    [
        "replicas",
        "temporal/replicas",
        'temporal: {replicas: "1\\n  image: {repository: injected}"}',
    ],
    [
        "shards",
        "temporal/historyShards",
        'temporal: {historyShards: "4\\n    persistence: {}"}',
    ],
]
