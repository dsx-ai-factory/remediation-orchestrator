# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Catalog Helmfile passthrough and image-override regression cases as data.

The state validation runner consumes the rejection rows, while the image
validation runner renders accepted overlays and applies their manifest queries.
Keeping payloads and expectations here separates the case matrix from execution.
"""

from .cases_common import (
    DIGEST,
    ENV_IMAGE_PAYLOAD,
    EXEC_IMAGE_PAYLOAD,
    EXTERNAL_POSTGRES_VALUES,
    EXTERNAL_TEMPORAL_ADDRESS,
    IMAGES_QUERY,
    MIRROR,
    POSTGRES_IMAGE_OVERRIDE_VALUES,
    SCHEMA_HOOK_QUERY,
    TEMPORAL_SERVER_DIGEST_VALUES,
)

# Rows: name, expected error, overlay payload. check_rejections runs each with `build`.
PASSTHROUGH_REJECTIONS = [
    [
        "hook-expected-image",
        "cnpg.expectedImage must be repository:tag or repository@sha256:<64 hex characters>",
        '{"cnpg":{"install":false,"expectedImage":"' + EXEC_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "hook-expected-image-install",
        "cnpg.expectedImage must be repository:tag when cnpg.install is true",
        '{"cnpg":{"install":true,"expectedImage":"' + ENV_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "image-postgresql",
        "postgresql.image must be repository:tag or repository@sha256:<64 hex characters>",
        '{"postgresql":{"image":"' + EXEC_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "image-temporal-server",
        "upstreamImages.temporalServer must be repository:tag or repository@sha256:<64 hex characters>",
        '{"upstreamImages":{"temporalServer":"' + ENV_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "image-temporal-admin-tools",
        "upstreamImages.temporalAdminTools must be repository:tag or repository@sha256:<64 hex characters>",
        '{"upstreamImages":{"temporalAdminTools":"' + EXEC_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "image-temporal-ui",
        "upstreamImages.temporalUi must be repository:tag or repository@sha256:<64 hex characters>",
        '{"upstreamImages":{"temporalUi":"' + ENV_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "image-collector",
        "upstreamImages.collector must be repository:tag or repository@sha256:<64 hex characters>",
        '{"upstreamImages":{"collector":"' + EXEC_IMAGE_PAYLOAD + '"}}',
    ],
    [
        "pt-pg-image",
        "postgresql.values.cluster.imageName is set by the stack from postgresql.image; set that state key instead",
        POSTGRES_IMAGE_OVERRIDE_VALUES,
    ],
    [
        "pt-pg-catalog",
        "postgresql.values.cluster.imageCatalogRef is set by the stack from postgresql.image",
        '{"postgresql":{"values":{"cluster":{"imageCatalogRef":{"kind":"ClusterImageCatalog","name":"postgresql"}}}}}',
    ],
    [
        "pt-pg-instances",
        "postgresql.values.cluster.instances is set by the stack from postgresql.instances",
        '{"postgresql":{"values":{"cluster":{"instances":3}}}}',
    ],
    [
        "pt-pg-storage-class",
        "postgresql.values.cluster.storage.storageClass is set by the stack from storageClass",
        '{"postgresql":{"values":{"cluster":{"storage":{"storageClass":"fast"}}}}}',
    ],
    [
        "pt-pg-pull-secrets",
        "postgresql.values.cluster.imagePullSecrets is set by the stack from imagePullSecrets",
        '{"postgresql":{"values":{"cluster":{"imagePullSecrets":[]}}}}',
    ],
    [
        "pt-pg-initdb",
        "postgresql.values.cluster.initdb is fixed by the stack",
        '{"postgresql":{"values":{"cluster":{"initdb":{"database":"other"}}}}}',
    ],
    [
        "pt-pg-name",
        "postgresql.values.fullnameOverride is fixed by the stack",
        '{"postgresql":{"values":{"fullnameOverride":"shared-db"}}}',
    ],
    [
        "pt-pg-recovery",
        "postgresql.values.mode is fixed by the stack: postgresql.values reaches both clusters",
        '{"postgresql":{"values":{"mode":"recovery"}}}',
    ],
    [
        "pt-pg-backup-secret-default",
        "postgresql.values.backups.secret.create must be false when backups are enabled",
        '{"postgresql":{"values":{"backups":{"enabled":true,"destinationPath":"s3://nro-backups/dev","secret":{"name":"nro-backups"}}}}}',
    ],
    [
        "pt-pg-backup-secret-create",
        "postgresql.values.backups.secret.create must be false when backups are enabled",
        '{"postgresql":{"values":{"backups":{"enabled":true,"destinationPath":"s3://nro-backups/dev","s3":{"accessKey":"AKIA","secretKey":"inline"},"secret":{"create":true}}}}}',
    ],
    [
        "pt-pg-backup-ca-create",
        "postgresql.values.backups.endpointCA.create must be false",
        '{"postgresql":{"values":{"backups":{"enabled":false,"endpointCA":{"create":true,"name":"s3-ca","value":"LS0t"}}}}}',
    ],
    [
        "pt-pg-null-parent",
        "postgresql.values.cluster must be a map of chart values (got null): it holds cluster.imageCatalogRef, which the stack sets",
        '{"postgresql":{"values":{"cluster":null}}}',
    ],
    [
        "pt-pg-null-leaf",
        "postgresql.values.cluster.imageName is set by the stack from postgresql.image",
        '{"postgresql":{"values":{"cluster":{"imageName":null}}}}',
    ],
    [
        "pt-pg-kind",
        "state: at '/postgresql/values': got string, want null or object (helmfile/state.schema.json)",
        '{"postgresql":{"values":"backups"}}',
    ],
    [
        "pt-pg-external",
        "postgresql.values is used only when database.mode or temporal.mode is managed",
        EXTERNAL_POSTGRES_VALUES,
    ],
    [
        "pt-temporal-external",
        "temporal.values is used only with temporal.mode=managed; with temporal.mode=external there is no nro-temporal release",
        '{"temporal":{"mode":"external","address":"'
        + EXTERNAL_TEMPORAL_ADDRESS
        + '","values":{"server":{"replicaCount":2}}}}',
    ],
    [
        "pt-temporal-image",
        "temporal.values.server.image is set by the stack from upstreamImages.temporalServer",
        '{"temporal":{"values":{"server":{"image":{"tag":"1.30.0"}}}}}',
    ],
    [
        "pt-temporal-replicas",
        "temporal.values.server.replicaCount is set by the stack from temporal.replicas",
        '{"temporal":{"values":{"server":{"replicaCount":3}}}}',
    ],
    [
        "pt-temporal-shards",
        "temporal.values.server.config.persistence.numHistoryShards is set by the stack from temporal.historyShards",
        '{"temporal":{"values":{"server":{"config":{"persistence":{"numHistoryShards":512}}}}}}',
    ],
    [
        "pt-temporal-datastore",
        "temporal.values.server.config.persistence.datastores.default.sql.connectAddr is fixed by the stack: the stores are the nro-temporal-db databases",
        '{"temporal":{"values":{"server":{"config":{"persistence":{"datastores":{"default":{"sql":{"connectAddr":"other-db:5432"}}}}}}}}}',
    ],
    [
        "pt-temporal-web",
        "temporal.values.web.enabled is set by the stack from temporal.web",
        '{"temporal":{"values":{"web":{"enabled":true}}}}',
    ],
    [
        "pt-temporal-name",
        "temporal.values.fullnameOverride is fixed by the stack: NRO and the bootstrap Jobs dial nro-temporal-frontend",
        '{"temporal":{"values":{"fullnameOverride":"temporal"}}}',
    ],
    [
        "pt-temporal-frontend-tls",
        "temporal.values.server.config.tls is fixed by the stack",
        '{"temporal":{"values":{"server":{"config":{"tls":{"frontend":{"server":{"enabled":true,"certFile":"/tls/tls.crt","keyFile":"/tls/tls.key"}}}}}}}}',
    ],
    [
        "pt-temporal-server-tls",
        "temporal.values.server.tls is fixed by the stack",
        '{"temporal":{"values":{"server":{"tls":{"frontend":{"enabled":true,"secretName":"frontend-tls"}}}}}}',
    ],
    [
        "pt-temporal-server-enabled",
        "temporal.values.server.enabled is fixed by the stack: nro-temporal runs the Temporal server",
        '{"temporal":{"values":{"server":{"enabled":false}}}}',
    ],
    [
        "pt-temporal-server-null",
        "temporal.values.server must be a map of chart values (got null)",
        '{"temporal":{"values":{"server":null}}}',
    ],
    [
        "pt-temporal-schema-update-null",
        "temporal.values.schema must be a map of chart values (got null): it holds schema.useHelmHooks, which the stack sets",
        '{"temporal":{"values":{"schema":null}}}',
    ],
    [
        "pt-temporal-schema-hooks",
        "temporal.values.schema.useHelmHooks is fixed by the stack: the schema Job runs as the release's pre-install,pre-upgrade hook",
        '{"temporal":{"values":{"schema":{"useHelmHooks":false}}}}',
    ],
    [
        "pt-temporal-schema-deadline",
        "temporal.values.schema.activeDeadlineSeconds is set by the stack from readiness.timeoutSeconds",
        '{"temporal":{"values":{"schema":{"activeDeadlineSeconds":60}}}}',
    ],
    [
        "pt-temporal-hook-annotation",
        "temporal.values.schema.jobAnnotations.helm.sh/hook sets a Helm lifecycle annotation: the stack owns helm.sh/* and meta.helm.sh/*",
        '{"temporal":{"values":{"schema":{"jobAnnotations":{"helm.sh/hook":"post-install"}}}}}',
    ],
    [
        "pt-temporal-extra-annotations-helm",
        "temporal.values.serviceAccount.extraAnnotations.meta.helm.sh/release-name sets a Helm lifecycle annotation",
        '{"temporal":{"values":{"serviceAccount":{"extraAnnotations":{"meta.helm.sh/release-name":"other"}}}}}',
    ],
    [
        "pt-temporal-schema-scalar",
        "temporal.values.schema must be a map of chart values (got string)",
        '{"temporal":{"values":{"schema":"disabled"}}}',
    ],
    [
        "pt-temporal-namespaces-create",
        "temporal.values.server.config.namespaces.create is fixed by the stack",
        '{"temporal":{"values":{"server":{"config":{"namespaces":{"create":true}}}}}}',
    ],
    [
        "pt-temporal-namespaces-null",
        "temporal.values.server.config.namespaces must be a map of chart values (got null)",
        '{"temporal":{"values":{"server":{"config":{"namespaces":null}}}}}',
    ],
    [
        "pt-collector-none",
        "telemetry.values is used only with telemetry.collector=managed; with telemetry.collector=none there is no nro-collector release",
        '{"telemetry":{"collector":"none","values":{"config":{"exporters":{}}}}}',
    ],
    [
        "pt-collector-receiver",
        "telemetry.values.config.receivers.otlp is fixed by the stack",
        '{"telemetry":{"values":{"config":{"receivers":{"otlp":null}}}}}',
    ],
    [
        "pt-collector-image",
        "telemetry.values.image is set by the stack from upstreamImages.collector",
        '{"telemetry":{"values":{"image":{"repository":"otel/opentelemetry-collector-contrib"}}}}',
    ],
    [
        "pt-collector-registry",
        "telemetry.values.global.imageRegistry is set by the stack from upstreamImages.collector",
        '{"telemetry":{"values":{"global":{"imageRegistry":"mirror.example.org"}}}}',
    ],
    [
        "pt-collector-pull-secrets",
        "telemetry.values.imagePullSecrets is set by the stack from imagePullSecrets",
        '{"telemetry":{"values":{"imagePullSecrets":[{"name":"other"}]}}}',
    ],
    [
        "pt-collector-mode",
        "telemetry.values.mode is fixed by the stack: NRO exports to the nro-collector Service on port 4318",
        '{"telemetry":{"values":{"mode":"daemonset"}}}',
    ],
    [
        "pt-collector-service",
        "telemetry.values.service.enabled is fixed by the stack: NRO exports to the nro-collector Service on port 4318",
        '{"telemetry":{"values":{"service":{"enabled":false}}}}',
    ],
    [
        "pt-collector-command",
        "telemetry.values.command is fixed by the stack: otelcol-k8s is the command of the collector image",
        '{"telemetry":{"values":{"command":{"name":"otelcol-contrib"}}}}',
    ],
    [
        "pt-temporal-ui-env",
        "temporal.values.web.additionalEnv replaces the list that sets TEMPORAL_UI_PUBLIC_PATH=/temporal while remediation-orchestrator.temporal.uiProxy.enabled is true",
        '{"temporal":{"web":true,"values":{"web":{"additionalEnv":[{"name":"FOO","value":"bar"}]}}},"remediation-orchestrator":{"temporal":{"uiProxy":{"enabled":true}}}}',
    ],
    [
        "pt-temporal-ui-env-null",
        "temporal.values.web.additionalEnv replaces the list that sets TEMPORAL_UI_PUBLIC_PATH=/temporal",
        '{"temporal":{"web":true,"values":{"web":{"additionalEnv":null}}},"remediation-orchestrator":{"temporal":{"uiProxy":{"enabled":true}}}}',
    ],
    # Each wired SQL_* name of the schema hook (SQL_PASSWORD by valueFrom, the others by value),
    # after an allowed entry, so the message must name the offending index.
    *[
        [
            "pt-temporal-admin-env-" + name.lower().replace("_", "-") + "-" + form,
            "temporal.values.admintools.additionalEnv[1] sets " + name + ", which the stack wires",
            '{"temporal":{"values":{"admintools":{"additionalEnv":[{"name":"EXAMPLE_OPTION","value":"on"},{"name":"'
            + name
            + '",'
            + source
            + "}]}}}}",
        ]
        for name, form, source in [
            ["SQL_PLUGIN", "value", '"value":"other"'],
            ["SQL_HOST", "value", '"value":"other"'],
            ["SQL_PORT", "value", '"value":"other"'],
            ["SQL_DATABASE", "value", '"value":"other"'],
            ["SQL_USER", "value", '"value":"other"'],
            ["SQL_PASSWORD", "value-from", '"valueFrom":{"secretKeyRef":{"name":"other","key":"value"}}'],
        ]
    ],
    [
        "pt-cnpg-not-installed",
        "cnpg.values is used only with cnpg.install: true",
        '{"cnpg":{"install":false,"values":{"resources":{}}}}',
    ],
    [
        "pt-cnpg-image",
        "cnpg.values.image is set by the stack from cnpg.expectedImage",
        '{"cnpg":{"install":true,"values":{"image":{"tag":"1.31.0"}}}}',
    ],
    [
        "pt-cnpg-namespace",
        "cnpg.values.namespaceOverride is set by the stack from cnpg.operatorNamespace",
        '{"cnpg":{"install":true,"values":{"namespaceOverride":"other"}}}',
    ],
    [
        "pt-cnpg-deployment",
        "cnpg.values.fullnameOverride is set by the stack from cnpg.operatorDeployment",
        '{"cnpg":{"install":true,"values":{"fullnameOverride":"other"}}}',
    ],
    [
        "pt-cnpg-name",
        "cnpg.values.nameOverride is fixed by the stack: the operator name is set by cnpg.operatorDeployment",
        '{"cnpg":{"install":true,"values":{"nameOverride":"other"}}}',
    ],
    [
        "pt-cnpg-service-name",
        "cnpg.values.service.name is fixed by the stack: the readiness gate waits for a ready endpoint of Service cnpg-webhook-service",
        '{"cnpg":{"install":true,"values":{"service":{"name":"other-webhook"}}}}',
    ],
    [
        "pt-cnpg-webhook-mutating",
        "cnpg.values.webhook.mutating.create is fixed by the stack",
        '{"cnpg":{"install":true,"values":{"webhook":{"mutating":{"create":false}}}}}',
    ],
    [
        "pt-cnpg-webhook-validating",
        "cnpg.values.webhook.validating.create is fixed by the stack",
        '{"cnpg":{"install":true,"values":{"webhook":{"validating":{"create":false}}}}}',
    ],
    [
        "pt-cnpg-crds",
        "cnpg.values.crds.create is fixed by the stack: the readiness gate waits for the CNPG CRDs",
        '{"cnpg":{"install":true,"values":{"crds":{"create":false}}}}',
    ],
    [
        "pt-images-kind",
        "state: at '/upstreamImages': got string, want object",
        '{"upstreamImages":"registry.example.org"}',
    ],
    [
        "pt-images-unknown",
        "state: at '/upstreamImages': additional properties 'temporalWorker' not allowed; the keys are collector, temporalAdminTools, temporalServer and temporalUi",
        '{"upstreamImages":{"temporalWorker":"temporalio/server:1.32.0"}}',
    ],
    [
        "pt-images-string",
        "state: at '/upstreamImages/collector': got number, want string",
        '{"upstreamImages":{"collector":5}}',
    ],
    [
        "pt-images-server-external",
        "upstreamImages.temporalServer is used only with temporal.mode=managed",
        '{"temporal":{"mode":"external","address":"'
        + EXTERNAL_TEMPORAL_ADDRESS
        + '"},"upstreamImages":{"temporalServer":"temporalio/server:1.32.0"}}',
    ],
    [
        "pt-images-ui-no-web",
        "upstreamImages.temporalUi is used only with temporal.mode=managed and temporal.web: true",
        '{"upstreamImages":{"temporalUi":"temporalio/ui:2.54.1"}}',
    ],
    [
        "pt-images-collector-none",
        "upstreamImages.collector is used only with telemetry.collector=managed",
        '{"telemetry":{"collector":"none"},"upstreamImages":{"collector":"otel/opentelemetry-collector-k8s:0.120.0"}}',
    ],
    [
        "pt-images-server-digest",
        "upstreamImages.temporalServer must be repository:tag (registry ports are supported; the managed Temporal chart takes no digest)",
        TEMPORAL_SERVER_DIGEST_VALUES,
    ],
    [
        "pt-images-admin-tools-digest",
        "upstreamImages.temporalAdminTools must be repository:tag (registry ports are supported; the managed Temporal chart takes no digest)",
        '{"upstreamImages":{"temporalAdminTools":"temporalio/admin-tools@' + DIGEST + '"}}',
    ],
    [
        "pt-images-admin-tools-bad-digest",
        "upstreamImages.temporalAdminTools digest references must be repository@sha256:<64 hex characters>",
        '{"temporal":{"mode":"external","address":"'
        + EXTERNAL_TEMPORAL_ADDRESS
        + '"},"upstreamImages":{"temporalAdminTools":"temporalio/admin-tools@sha256:abc"}}',
    ],
    [
        "pt-images-collector-untagged",
        "upstreamImages.collector must be repository:tag or repository@sha256:<64 hex characters>",
        '{"upstreamImages":{"collector":"otel/opentelemetry-collector-k8s"}}',
    ],
]

# Rows: name, expected error, overlay payload; each must fail on both `build` and `list`.
REJECT_BUILD_AND_LIST_CASES = [
    (
        "pt-pg-image",
        "postgresql.values.cluster.imageName is set by the stack from postgresql.image",
        POSTGRES_IMAGE_OVERRIDE_VALUES,
    ),
    (
        "pt-pg-external",
        "postgresql.values is used only when database.mode or temporal.mode is managed",
        EXTERNAL_POSTGRES_VALUES,
    ),
    (
        "pt-images-server-digest",
        "upstreamImages.temporalServer must be repository:tag (registry ports are supported; the managed Temporal chart takes no digest)",
        TEMPORAL_SERVER_DIGEST_VALUES,
    ),
]

# Rows: name, overlay payload, then Helmfile selector arguments. Renders are saved
# as pt-<name>.yaml for PASSTHROUGH_CHECKS; collector-exporter is checked separately
# in validation_images.check_passthrough because its ConfigMap contains nested YAML.
PASSTHROUGH_RENDERS = [
    [
        "postgresql-backups",
        '{"postgresql":{"values":{"backups":{"enabled":true,"destinationPath":"s3://nro-backups/dev","endpointURL":"https://s3.example.org","s3":{"inheritFromIAMRole":true},"secret":{"create":false,"name":"nro-backups"},"retentionPolicy":"14d"},"cluster":{"resources":{"limits":{"memory":"1Gi"}}}}}}',
        "-l",
        "name=nro-db",
        "-l",
        "name=nro-temporal-db",
    ],
    [
        "collector-exporter",
        '{"telemetry":{"values":{"config":{"exporters":{"otlphttp":{"endpoint":"https://otel.example.org:4318"}},"service":{"pipelines":{"traces":{"exporters":["otlphttp"]}}}}}}}',
        "-l",
        "name=nro-collector",
    ],
    [
        "temporal-resources",
        '{"temporal":{"values":{"server":{"resources":{"limits":{"memory":"2Gi"}}}}}}',
        "-l",
        "name=nro-temporal",
    ],
    [
        "cnpg-resources",
        '{"cnpg":{"install":true,"values":{"resources":{"limits":{"memory":"300Mi"}}}}}',
        "-l",
        "name=cnpg",
    ],
    [
        "temporal-ui-env",
        '{"temporal":{"web":true,"values":{"web":{"additionalEnv":[{"name":"TEMPORAL_UI_PUBLIC_PATH","value":"/temporal"},{"name":"TEMPORAL_UI_EXTRA","value":"on"}]}}},"remediation-orchestrator":{"temporal":{"uiProxy":{"enabled":true}}}}',
        "-l",
        "name=nro-temporal",
    ],
    [
        "temporal-admin-env",
        '{"temporal":{"values":{"admintools":{"additionalEnv":[{"name":"EXAMPLE_OPTION","value":"on"},{"name":"SQL_CONNECT_ATTRIBUTES","value":"application_name=nro-schema"},{"name":"SQL_TLS","value":"true"},{"name":"SQL_TLS_CA_FILE","value":"/etc/ca/ca.crt"}],"additionalEnvSecretName":"schema-env","additionalEnvConfigMapName":"schema-tuning"}}}}',
        "-l",
        "name=nro-temporal",
    ],
    [
        "images",
        '{"imagePullSecrets":[{"name":"mirror-pull"}],"temporal":{"web":true},"upstreamImages":{\n  "temporalServer":"'
        + MIRROR
        + '/temporalio/server:1.32.0",\n  "temporalAdminTools":"'
        + MIRROR
        + '/temporalio/admin-tools:1.32.0",\n  "temporalUi":"'
        + MIRROR
        + '/temporalio/ui:2.54.1",\n  "collector":"'
        + MIRROR
        + "/otel/opentelemetry-collector-k8s@"
        + DIGEST
        + '"}}',
        "-l",
        "name=nro-db",
        "-l",
        "name=nro-temporal",
        "-l",
        "name=nro-collector",
        "-l",
        "component=bootstrap",
    ],
    [
        "images-external",
        '{"temporal":{"mode":"external","address":"'
        + EXTERNAL_TEMPORAL_ADDRESS
        + '"},"upstreamImages":{"temporalAdminTools":"'
        + MIRROR
        + "/temporalio/admin-tools@"
        + DIGEST
        + '"}}',
        "-l",
        "name=nro-bootstrap",
    ],
]

# Rows: PASSTHROUGH_RENDERS name, failure message, then jq arguments run over
# that render's slurped documents.
PASSTHROUGH_CHECKS = [
    [
        "postgresql-backups",
        "postgresql.values must add the backup block and resources to both CNPG clusters and keep the wired values",
        '\n  [.[] | select(.kind == "Cluster")] as $clusters\n  | ($clusters | map(.metadata.name) | sort) == ["nro-db", "nro-temporal-db"]\n    and ($clusters | all(.spec.backup.barmanObjectStore.destinationPath == "s3://nro-backups/dev"\n      and .spec.backup.barmanObjectStore.s3Credentials.inheritFromIAMRole == true\n      and .spec.backup.retentionPolicy == "14d"\n      and .spec.resources.limits.memory == "1Gi" and .spec.resources.requests.memory == "256Mi"\n      and .spec.storage.size == "2Gi"))\n    and ([$clusters[].spec.bootstrap.initdb.database] | sort) == ["remediation-orchestrator", "temporal"]\n    and ([.[] | select(.kind == "ScheduledBackup") | .spec.cluster.name] | sort) == ["nro-db", "nro-temporal-db"]\n',
    ],
    [
        "temporal-resources",
        "temporal.values must reach the nro-temporal server Deployments",
        '\n  [.[] | select(.kind == "Deployment" and (.metadata.name | startswith("nro-temporal-")) and .metadata.name != "nro-temporal-web")\n    | .spec.template.spec.containers[0].resources] as $resources\n  | ($resources | length) == 4 and ($resources | all(.limits.memory == "2Gi" and .requests.cpu == "100m"))\n',
    ],
    [
        "cnpg-resources",
        "cnpg.values must reach the operator Deployment",
        '\n  [.[] | select(.kind == "Deployment" and .metadata.name == "cnpg-cloudnative-pg") | .spec.template.spec.containers[0].resources.limits.memory] == ["300Mi"]\n',
    ],
    [
        "temporal-ui-env",
        "temporal.values.web.additionalEnv must reach nro-temporal-web with the public path kept",
        '\n  [.[] | select(.kind == "Deployment" and .metadata.name == "nro-temporal-web") | .spec.template.spec.containers[0].env[]\n    | select(.name | startswith("TEMPORAL_UI_")) | {(.name): .value}] | add\n  | .TEMPORAL_UI_PUBLIC_PATH == "/temporal" and .TEMPORAL_UI_EXTRA == "on"\n',
    ],
    [
        "temporal-admin-env",
        "temporal.values.admintools additionalEnv tuning and envFrom must reach both migration containers and leave the wired SQL_* variables single",
        "--arg",
        "sa",
        "default",
        "--arg",
        "ns",
        "remediation-orchestrator-dev",
        SCHEMA_HOOK_QUERY
        + """
  and ($migrations | all(
    ([.env[] | {(.name): .value}] | add) as $env
    | $env.EXAMPLE_OPTION == "on"
    and $env.SQL_CONNECT_ATTRIBUTES == "application_name=nro-schema"
    and $env.SQL_TLS == "true"
    and $env.SQL_TLS_CA_FILE == "/etc/ca/ca.crt"
    and .envFrom == [{secretRef: {name: "schema-env"}}, {configMapRef: {name: "schema-tuning"}}]))
""",
    ],
    [
        "images",
        "upstreamImages must redirect the Temporal server, UI, admin-tools and collector images, and imagePullSecrets must reach every managed pod",
        "--arg",
        "mirror",
        MIRROR,
        "--arg",
        "digest",
        DIGEST,
        IMAGES_QUERY
        + ' as $images\n  | [.[] | select(.kind == "Deployment" or .kind == "Job" or .kind == "Pod") | select(.metadata.name | endswith("-ping-test") | not)\n      | (if .kind == "Pod" then .spec else .spec.template.spec end).imagePullSecrets] as $secrets\n  | ($images | map(select(.pod == "nro-temporal-frontend")) | map(.image)) == [$mirror + "/temporalio/server:1.32.0"]\n    and ($images | map(select(.pod == "nro-temporal-web")) | map(.image)) == [$mirror + "/temporalio/ui:2.54.1"]\n    and ($images | map(select(.pod == "nro-collector")) | map(.image)) == [$mirror + "/otel/opentelemetry-collector-k8s@" + $digest]\n    and ($images | map(select(.image | contains("admin-tools"))) | map(.pod | sub("-[0-9a-f]+$"; "")) | unique) == ["nro-bootstrap-temporal", "nro-temporal-schema"]\n    and ($images | map(select(.image | contains("admin-tools"))) | all(.image == $mirror + "/temporalio/admin-tools:1.32.0"))\n    and ($images | map(select(.image | test("(^|/)(temporalio|otel)/"))) | all(.image | startswith($mirror + "/")))\n    and ($secrets | length) >= 8 and ($secrets | all(. == [{name: "mirror-pull"}]))\n    and ([.[] | select(.kind == "Cluster") | .spec.imagePullSecrets] == [[{name: "mirror-pull"}]])\n',
    ],
    [
        "images",
        "the Temporal schema hook must keep its contract with mirrored images and pull Secrets",
        "--arg",
        "sa",
        "default",
        "--arg",
        "ns",
        "remediation-orchestrator-dev",
        SCHEMA_HOOK_QUERY,
    ],
    [
        "images-external",
        "upstreamImages.temporalAdminTools supports digest references for external Temporal",
        "--arg",
        "image",
        MIRROR + "/temporalio/admin-tools@" + DIGEST,
        IMAGES_QUERY
        + ' | map(select(.pod | startswith("nro-bootstrap-temporal-"))) | length == 1 and .[0].name == "temporal" and .[0].image == $image',
    ],
]
