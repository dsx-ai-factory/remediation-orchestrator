# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Catalog invalid backing-service and bootstrap configurations for Helmfile tests.

The state validation runner feeds these payloads to Helmfile build and checks
their expected diagnostics; command execution lives in the runner, not this catalog.
"""

from .cases_common import (
    EXTERNAL_TEMPORAL_ADDRESS,
)

# Rows: name, expected error, overlay payload. check_rejections runs each with `build`.
BOOTSTRAP_REJECTIONS = [
    [
        "ds-bootstrap-job-managed",
        "temporal.bootstrapJob: false requires temporal.mode=external: the managed Temporal server starts empty, and the bootstrap Temporal Job creates its namespace and search attributes",
        '{"temporal":{"bootstrapJob":false}}',
    ],
    [
        "ds-bootstrap-job-manage",
        "temporal.management=manage requires temporal.bootstrapJob: true",
        '{"temporal":{"mode":"external","address":"'
        + EXTERNAL_TEMPORAL_ADDRESS
        + '","bootstrapJob":false,"management":"manage"}}',
    ],
]

# Rows: name, expected error, overlay payload. check_rejections runs each with `build`.
SERVICE_REJECTIONS = [
    [
        "ds-db-mode",
        "state: at '/database/mode': value must be one of 'managed', 'external' (helmfile/state.schema.json)",
        '{"database":{"mode":"shared"}}',
    ],
    [
        "ds-db-secret-missing",
        "database.mode=external requires database.existingSecret: an existing Secret in the namespace holding the connection string under database.connectionStringKey",
        '{"database":{"mode":"external"}}',
    ],
    [
        "ds-db-secret-null",
        "database.mode=external requires database.existingSecret",
        '{"database":{"mode":"external","existingSecret":null}}',
    ],
    [
        "ds-db-secret-managed",
        "database.existingSecret is used only with database.mode=external; the managed database creates nro-db-app",
        '{"database":{"existingSecret":"shared-db-app"}}',
    ],
    [
        "ds-db-key",
        "database.connectionStringKey must be a non-empty string",
        '{"database":{"connectionStringKey":""}}',
    ],
    [
        "ds-temporal-mode",
        "state: at '/temporal/mode': value must be one of 'managed', 'external'",
        '{"temporal":{"mode":"remote"}}',
    ],
    [
        "ds-temporal-address-missing",
        "temporal.mode=external requires temporal.address as host:port, e.g. temporal-frontend.temporal.svc:7233",
        '{"temporal":{"mode":"external"}}',
    ],
    [
        "ds-temporal-address-null",
        "temporal.mode=external requires temporal.address as host:port",
        '{"temporal":{"mode":"external","address":null}}',
    ],
    [
        "ds-temporal-address-scheme",
        "temporal.address must be host:port without a scheme or path (got http://temporal.example.invalid:7233)",
        '{"temporal":{"mode":"external","address":"http://temporal.example.invalid:7233"}}',
    ],
    [
        "ds-temporal-address-number",
        "state: at '/temporal/address': got number, want null or string",
        '{"temporal":{"mode":"external","address":12345}}',
    ],
    [
        "ds-temporal-address-list",
        "state: at '/temporal/address': got array, want null or string",
        '{"temporal":{"mode":"external","address":["temporal.example.invalid:7233"]}}',
    ],
    [
        "ds-temporal-web",
        "temporal.web deploys the managed Temporal UI; with temporal.mode=external set temporal.web: false and point temporal.uiUrl at the existing UI",
        '{"temporal":{"mode":"external","address":"temporal.example.invalid:7233","web":true}}',
    ],
    [
        "ds-temporal-address-managed",
        "temporal.address is used only with temporal.mode=external; the managed server is nro-temporal-frontend",
        '{"temporal":{"address":"temporal.example.invalid:7233"}}',
    ],
    [
        "ds-temporal-management",
        "state: at '/temporal/management': value must be one of 'verify', 'manage'",
        '{"temporal":{"management":"create"}}',
    ],
    [
        "ds-temporal-auth-mode",
        "state: at '/temporal/auth/mode': value must be one of 'none', 'apiKey', 'mtls'",
        '{"temporal":{"mode":"external","address":"temporal.example.invalid:7233","auth":{"mode":"token"}}}',
    ],
    [
        "ds-temporal-auth-apikey",
        "temporal.auth.mode=apiKey requires temporal.auth.apiKey.existingSecret",
        '{"temporal":{"mode":"external","address":"temporal.example.invalid:7233","auth":{"mode":"apiKey"}}}',
    ],
    [
        "ds-temporal-auth-mtls",
        "temporal.auth.mode=mtls requires temporal.auth.mtls.existingSecret",
        '{"temporal":{"mode":"external","address":"temporal.example.invalid:7233","auth":{"mode":"mtls","mtls":null}}}',
    ],
    [
        "ds-temporal-auth-managed",
        "temporal.auth is used only with temporal.mode=external; the managed server accepts no credentials",
        '{"temporal":{"auth":{"mode":"apiKey","apiKey":{"existingSecret":"t-key"}}}}',
    ],
    [
        "ds-collector-mode",
        "state: at '/telemetry/collector': value must be one of 'managed', 'external', 'none'",
        '{"telemetry":{"collector":"off"}}',
    ],
    [
        "ds-collector-endpoint-missing",
        "telemetry.collector=external requires telemetry.metricsEndpoint or telemetry.tracesEndpoint",
        '{"telemetry":{"collector":"external"}}',
    ],
    [
        "ds-collector-endpoint-unused",
        "telemetry endpoints are used only with telemetry.collector=external",
        '{"telemetry":{"collector":"none","tracesEndpoint":"otel.example.invalid:4318"}}',
    ],
    [
        "ds-cnpg-unused",
        "cnpg.install: true installs the operator for managed databases, but database.mode and temporal.mode are both external",
        '{"cnpg":{"install":true},"database":{"mode":"external","existingSecret":"shared-db-app"},"temporal":{"mode":"external","address":"temporal.example.invalid:7233"}}',
    ],
    [
        "ds-db-key-managed",
        "database.connectionStringKey must be uri with database.mode=managed; CNPG stores the connection string under uri",
        '{"database":{"connectionStringKey":"dsn"}}',
    ],
    [
        "ds-collector-endpoint-bool",
        "state: at '/telemetry/metricsEndpoint': got boolean, want null or string",
        '{"telemetry":{"collector":"external","metricsEndpoint":false}}',
    ],
    [
        "ds-collector-endpoint-number",
        "state: at '/telemetry/metricsEndpoint': got number, want null or string",
        '{"telemetry":{"collector":"external","metricsEndpoint":0}}',
    ],
    [
        "ds-collector-endpoint-list",
        "state: at '/telemetry/tracesEndpoint': got array, want null or string",
        '{"telemetry":{"collector":"external","tracesEndpoint":["otel.example.invalid:4318"]}}',
    ],
    [
        "ds-collector-endpoint-url",
        "telemetry.metricsEndpoint must be an OTLP/HTTP host:port (got http://otel.example.invalid:4318)",
        '{"telemetry":{"collector":"external","metricsEndpoint":"http://otel.example.invalid:4318"}}',
    ],
    [
        "ds-migrations-volumes-kind",
        "state: at '/bootstrap/migrations/extraVolumes': got string, want array",
        '{"bootstrap":{"migrations":{"extraVolumes":"database-tls"}}}',
    ],
]
