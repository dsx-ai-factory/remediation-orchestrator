{{/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */}}

{{/* The managed upstream releases' passthrough keys and the upstream image overrides.
passthrough.yaml.gotmpl writes the passthrough as each release's values layer after the stack's;
upstream.validate runs once when the Helmfile state loads, before
release selection, so every command checks the whole state. */}}

{{/* The release each passthrough key reaches. */}}
{{- define "passthrough.releases" -}}
cnpg.values: [cnpg]
postgresql.values: [nro-db, nro-temporal-db]
temporal.values: [nro-temporal]
telemetry.values: [nro-collector]
{{- end -}}

{{/* Chart values the stack wires, per passthrough key. from: the state key that sets it.
fixed: why nothing may change it. A path also protects every map above it: replacing a parent
with null or a scalar would drop the wired value. */}}
{{- define "passthrough.protected" -}}
cnpg.values:
  fullnameOverride: {from: cnpg.operatorDeployment}
  nameOverride: {fixed: "the operator name is set by cnpg.operatorDeployment"}
  namespaceOverride: {from: cnpg.operatorNamespace}
  image: {from: cnpg.expectedImage}
  config.clusterWide: {fixed: "the operator must reconcile the database clusters in the NRO namespace"}
  service.name: {fixed: "the readiness gate waits for a ready endpoint of Service cnpg-webhook-service"}
  webhook.mutating.create: {fixed: "the readiness gate waits for the CA bundle of cnpg-mutating-webhook-configuration"}
  webhook.validating.create: {fixed: "the readiness gate waits for the CA bundle of cnpg-validating-webhook-configuration"}
  crds.create: {fixed: "the readiness gate waits for the CNPG CRDs the operator release installs"}
postgresql.values:
  fullnameOverride: {fixed: "NRO, the bootstrap Jobs and Temporal reach the clusters as nro-db and nro-temporal-db (Services <name>-rw, Secrets <name>-app)"}
  nameOverride: {fixed: "NRO, the bootstrap Jobs and Temporal reach the clusters as nro-db and nro-temporal-db (Services <name>-rw, Secrets <name>-app)"}
  namespaceOverride: {from: namespace}
  type: {from: postgresql.image}
  version: {from: postgresql.image}
  imageCatalog: {from: postgresql.image}
  cluster.imageName: {from: postgresql.image}
  cluster.imageCatalogRef: {from: postgresql.image}
  cluster.imagePullSecrets: {from: imagePullSecrets}
  cluster.instances: {from: postgresql.instances}
  cluster.storage.size: {from: postgresql.storage.size}
  cluster.storage.storageClass: {from: storageClass}
  cluster.initdb: {fixed: "each release creates its own database and owner (remediation-orchestrator; temporal and temporal_visibility)"}
  mode: {fixed: "postgresql.values reaches both clusters, and a recovery bootstraps one cluster from its own backup"}
  recovery: {fixed: "postgresql.values reaches both clusters, and a recovery bootstraps one cluster from its own backup"}
temporal.values:
  fullnameOverride: {fixed: "NRO and the bootstrap Jobs dial nro-temporal-frontend"}
  nameOverride: {fixed: "NRO and the bootstrap Jobs dial nro-temporal-frontend"}
  imagePullSecrets: {from: imagePullSecrets}
  server.image: {from: upstreamImages.temporalServer}
  admintools.image: {from: upstreamImages.temporalAdminTools}
  web.image: {from: upstreamImages.temporalUi}
  web.enabled: {from: temporal.web}
  web.service.port: {fixed: "the NRO Temporal UI proxy targets nro-temporal-web:8080"}
  server.replicaCount: {from: temporal.replicas}
  server.config.persistence.numHistoryShards: {from: temporal.historyShards}
  server.frontend.service.port: {fixed: "NRO and the bootstrap Jobs dial nro-temporal-frontend on port 7233"}
  server.config.persistence.defaultStore: {fixed: "the stores are the nro-temporal-db databases temporal and temporal_visibility"}
  server.config.persistence.visibilityStore: {fixed: "the stores are the nro-temporal-db databases temporal and temporal_visibility"}
{{- range $store := list "default" "visibility" }}
  server.config.persistence.datastores.{{ $store }}.cassandra: {fixed: "the persistence is the managed PostgreSQL cluster nro-temporal-db"}
  server.config.persistence.datastores.{{ $store }}.elasticsearch: {fixed: "the persistence is the managed PostgreSQL cluster nro-temporal-db"}
{{- range $field := list "pluginName" "databaseName" "connectAddr" "host" "port" "connectProtocol" "user" "password" "passwordCommand" "existingSecret" "secretKey" "createDatabase" "manageSchema" }}
  server.config.persistence.datastores.{{ $store }}.sql.{{ $field }}: {fixed: "the stores are the nro-temporal-db databases temporal and temporal_visibility, read with Secret nro-temporal-db-app; the release's pre-install hook migrates both"}
{{- end }}
{{- end }}
  # Two inputs turn on server TLS: the server.tls stanza (volumes, mounts and a generated
  # config.tls block) and the raw server.config.tls merged on top of it.
  server.tls: {fixed: "NRO and the bootstrap Jobs connect as temporal.auth says, plain gRPC in managed mode"}
  server.config.tls: {fixed: "NRO and the bootstrap Jobs connect as temporal.auth says, plain gRPC in managed mode"}
  server.enabled: {fixed: "nro-temporal runs the Temporal server"}
  server.config.namespaces.create: {fixed: "the bootstrap Jobs register the NRO namespace and search attributes; the chart's namespace Job would duplicate them"}
  schema.useHelmHooks: {fixed: "the schema Job runs as the release's pre-install,pre-upgrade hook so both stores are migrated before the servers roll"}
  schema.enabled: {fixed: "the schema Job always runs as the release's pre-install,pre-upgrade hook"}
  schema.activeDeadlineSeconds: {from: readiness.timeoutSeconds}
telemetry.values:
  fullnameOverride: {fixed: "NRO exports to nro-collector.<namespace>.svc:4318"}
  nameOverride: {fixed: "NRO exports to nro-collector.<namespace>.svc:4318"}
  namespaceOverride: {from: namespace}
  image: {from: upstreamImages.collector}
  global.imageRegistry: {from: upstreamImages.collector}
  imagePullSecrets: {from: imagePullSecrets}
  config.receivers.otlp: {fixed: "NRO exports OTLP/HTTP to nro-collector port 4318"}
  ports.otlp-http: {fixed: "NRO exports OTLP/HTTP to nro-collector port 4318"}
  alternateConfig: {fixed: "it replaces config, and with it the OTLP receiver NRO exports to"}
  mode: {fixed: "NRO exports to the nro-collector Service on port 4318, which the chart renders in deployment mode"}
  service.enabled: {fixed: "NRO exports to the nro-collector Service on port 4318"}
  command: {fixed: "otelcol-k8s is the command of the collector image in locks/upstream.lock.json; an upstreamImages.collector mirror must ship the same binary"}
{{- end -}}

{{/* Writes string, boolean, number, map, list or null for the value, for messages. */}}
{{- define "passthrough.kind" -}}
{{- if kindIs "invalid" . }}null
{{- else if kindIs "string" . }}string
{{- else if kindIs "bool" . }}boolean
{{- else if kindIs "map" . }}map
{{- else if kindIs "slice" . }}list
{{- else }}number
{{- end -}}
{{- end -}}

{{/* The passthrough map at key (for example temporal.values): {} when null. The state schema
(helmfile/state.schema.json) has checked that it is a map or null. Args: values (the state), key. */}}
{{- define "passthrough.get" -}}
{{- $parts := splitList "." .key -}}
{{- index (index .values (first $parts)) (last $parts) | default dict | toYaml -}}
{{- end -}}

{{/* Fails on any map key under node that starts with helm.sh/ or meta.helm.sh/, walking maps and
lists. Strings, such as extraObjects manifests, are not walked. Args: node, path (for messages). */}}
{{- define "passthrough.reservedKeys" -}}
{{- $path := .path -}}
{{- if kindIs "map" .node -}}
{{- range $key, $value := .node -}}
{{- $at := printf "%s.%s" $path $key -}}
{{- if or (hasPrefix "helm.sh/" $key) (hasPrefix "meta.helm.sh/" $key) -}}
{{- fail (printf "%s sets a Helm lifecycle annotation: the stack owns helm.sh/* and meta.helm.sh/* (hook ordering, delete policies, resource retention and release ownership)" $at) -}}
{{- end -}}
{{- include "passthrough.reservedKeys" (dict "node" $value "path" $at) -}}
{{- end -}}
{{- else if kindIs "slice" .node -}}
{{- range $i, $item := .node -}}
{{- include "passthrough.reservedKeys" (dict "node" $item "path" (printf "%s[%d]" $path $i)) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Fail-closed checks of the passthrough keys and upstreamImages. Args: the state. The state
schema (helmfile/state.schema.json) has checked every kind, key and mode, including that
remediation-orchestrator.temporal.uiProxy is a map, and validate (helmfile/_validate.tpl) the
form of every image override. */}}
{{- define "upstream.validate" -}}
{{- $v := . -}}
{{- $dbManaged := eq $v.database.mode "managed" -}}
{{- $temporalManaged := eq $v.temporal.mode "managed" -}}
{{- $collectorManaged := eq $v.telemetry.collector "managed" -}}

{{- /* Each passthrough reaches only a release the stack deploys. */ -}}
{{- $passthrough := dict -}}
{{- range $key, $releases := include "passthrough.releases" . | fromYaml -}}
{{- $_ := set $passthrough $key (include "passthrough.get" (dict "values" $v "key" $key) | fromYaml) -}}
{{- end -}}
{{- if and (index $passthrough "cnpg.values") (not (index $v.cnpg "install")) -}}
{{- fail "cnpg.values is used only with cnpg.install: true, which deploys the cnpg operator release" -}}
{{- end -}}
{{- if and (index $passthrough "postgresql.values") (not $dbManaged) (not $temporalManaged) -}}
{{- fail "postgresql.values is used only when database.mode or temporal.mode is managed; with both external there is no CNPG cluster" -}}
{{- end -}}
{{- if and (index $passthrough "temporal.values") (not $temporalManaged) -}}
{{- fail "temporal.values is used only with temporal.mode=managed; with temporal.mode=external there is no nro-temporal release" -}}
{{- end -}}
{{- if and (index $passthrough "telemetry.values") (not $collectorManaged) -}}
{{- fail (printf "telemetry.values is used only with telemetry.collector=managed; with telemetry.collector=%s there is no nro-collector release" $v.telemetry.collector) -}}
{{- end -}}

{{- /* temporal.values.schema carries the schema hook's ordering, so a schema that is not a map is
reported against schema.useHelmHooks rather than the first protected schema key in sort order. */ -}}
{{- $temporal := index $passthrough "temporal.values" -}}
{{- if and (hasKey $temporal "schema") (not (kindIs "map" (index $temporal "schema"))) -}}
{{- fail (printf "temporal.values.schema must be a map of chart values (got %s): it holds schema.useHelmHooks, which the stack sets" (include "passthrough.kind" (index $temporal "schema"))) -}}
{{- end -}}

{{- /* No passthrough may set, or replace a parent of, a value the stack wires. */ -}}
{{- range $key, $protected := include "passthrough.protected" . | fromYaml -}}
{{- $values := index $passthrough $key -}}
{{- range $path, $owner := $protected -}}
{{- $segments := splitList "." $path -}}
{{- $node := $values -}}
{{- $present := true -}}
{{- range $i, $segment := $segments -}}
{{- if $present -}}
{{- if and (kindIs "map" $node) (hasKey $node $segment) -}}
{{- $node = index $node $segment -}}
{{- $at := join "." (slice $segments 0 (add1 $i)) -}}
{{- if eq (add1 $i) (len $segments) -}}
{{- if hasKey $owner "from" -}}
{{- fail (printf "%s.%s is set by the stack from %s; set that state key instead" $key $path (index $owner "from")) -}}
{{- end -}}
{{- fail (printf "%s.%s is fixed by the stack: %s" $key $path (index $owner "fixed")) -}}
{{- else if not (kindIs "map" $node) -}}
{{- fail (printf "%s.%s must be a map of chart values (got %s): it holds %s, which the stack sets" $key $at (include "passthrough.kind" $node) $path) -}}
{{- end -}}
{{- else -}}
{{- $present = false -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* The stack owns every Helm lifecycle annotation: chart 1.x writes schema.jobAnnotations after
its own hook annotations, so an operator helm.sh/hook would move the schema Job after the servers. */ -}}
{{- include "passthrough.reservedKeys" (dict "node" $temporal "path" "temporal.values") -}}

{{- /* Chart 1.x appends admintools.additionalEnv after the SQL_* variables it wires into the schema
hook's migration containers, and Kubernetes keeps the last duplicate, so these names would point the
migration at another database. Other names, envFrom (which explicit env overrides) and the SQL_TLS*
and SQL_CONNECT_ATTRIBUTES tuning stay open. */ -}}
{{- $admintools := index $temporal "admintools" -}}
{{- if kindIs "map" $admintools -}}
{{- $adminEnv := index $admintools "additionalEnv" -}}
{{- if kindIs "slice" $adminEnv -}}
{{- range $i, $entry := $adminEnv -}}
{{- if and (kindIs "map" $entry) (has (toString (index $entry "name")) (list "SQL_PLUGIN" "SQL_HOST" "SQL_PORT" "SQL_DATABASE" "SQL_USER" "SQL_PASSWORD")) -}}
{{- fail (printf "temporal.values.admintools.additionalEnv[%d] sets %s, which the stack wires: the schema hook's migration containers reach the nro-temporal-db stores with SQL_PLUGIN, SQL_HOST, SQL_PORT, SQL_DATABASE, SQL_USER and SQL_PASSWORD (Secret nro-temporal-db-app), and a later duplicate would override them; remove the entry" $i (toString (index $entry "name"))) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* web.additionalEnv is a list, so a passthrough replaces the stack's, which sets
TEMPORAL_UI_PUBLIC_PATH=/temporal (values/temporal.yaml.gotmpl) while the NRO chart's Temporal UI
proxy serves the UI under /temporal. */ -}}
{{- $web := index (index $passthrough "temporal.values") "web" -}}
{{- if and ($v | get "remediation-orchestrator.temporal.uiProxy.enabled" false) (kindIs "map" $web) (hasKey $web "additionalEnv") -}}
{{- $kept := false -}}
{{- $env := index $web "additionalEnv" -}}
{{- if kindIs "slice" $env -}}
{{- range $entry := $env -}}
{{- if and (kindIs "map" $entry) (eq (toString (index $entry "name")) "TEMPORAL_UI_PUBLIC_PATH") (eq (toString (index $entry "value")) "/temporal") }}{{ $kept = true }}{{ end -}}
{{- end -}}
{{- end -}}
{{- if not $kept -}}
{{- fail "temporal.values.web.additionalEnv replaces the list that sets TEMPORAL_UI_PUBLIC_PATH=/temporal while remediation-orchestrator.temporal.uiProxy.enabled is true, and the proxied UI needs it; add {name: TEMPORAL_UI_PUBLIC_PATH, value: /temporal} to the list" -}}
{{- end -}}
{{- end -}}

{{- /* Backup credentials and the object store's CA come from existing objects. Both clusters render
the same postgresql.values, so a chart-created Secret or ConfigMap (the chart's default is
backups.secret.create: true) would be created twice under backups.secret.name, or hold inline
credentials. */ -}}
{{- $backups := index (index $passthrough "postgresql.values") "backups" -}}
{{- if kindIs "map" $backups -}}
{{- if index $backups "enabled" -}}
{{- $secret := index $backups "secret" -}}
{{- if not (and (kindIs "map" $secret) (kindIs "bool" (index $secret "create")) (not (index $secret "create"))) -}}
{{- fail "postgresql.values.backups.secret.create must be false when backups are enabled: both clusters render the same values, so the chart would create the credentials Secret twice or from inline values; create the Secret yourself and name it in backups.secret.name" -}}
{{- end -}}
{{- end -}}
{{- $ca := index $backups "endpointCA" -}}
{{- if and (kindIs "map" $ca) (index $ca "create") -}}
{{- fail "postgresql.values.backups.endpointCA.create must be false: both clusters render the same values, so the chart would create the CA ConfigMap twice; create it yourself and name it in backups.endpointCA.name" -}}
{{- end -}}
{{- end -}}

{{- /* Upstream image overrides: empty uses the lock. validate has checked each one's form. */ -}}
{{- range $key, $ref := $v.upstreamImages -}}
{{- if $ref -}}
{{- if and (eq $key "temporalServer") (not $temporalManaged) -}}
{{- fail "upstreamImages.temporalServer is used only with temporal.mode=managed" -}}
{{- end -}}
{{- if and (eq $key "temporalUi") (not (and $temporalManaged $v.temporal.web)) -}}
{{- fail "upstreamImages.temporalUi is used only with temporal.mode=managed and temporal.web: true" -}}
{{- end -}}
{{- if and (eq $key "collector") (not $collectorManaged) -}}
{{- fail "upstreamImages.collector is used only with telemetry.collector=managed" -}}
{{- end -}}
{{- /* The Temporal chart joins repository and tag; the bootstrap and collector charts also take a digest. */ -}}
{{- $temporalChart := or (has $key (list "temporalServer" "temporalUi")) (and (eq $key "temporalAdminTools") $temporalManaged) -}}
{{- if and $temporalChart (contains "@" $ref) -}}
{{- fail (printf "upstreamImages.%s must be repository:tag (registry ports are supported; the managed Temporal chart takes no digest)" $key) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
