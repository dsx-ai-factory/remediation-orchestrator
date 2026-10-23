{{/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: LicenseRef-NvidiaProprietary
 *
 * NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
 * property and proprietary rights in and to this material, related
 * documentation and any modifications thereto. Any use, reproduction,
 * disclosure or distribution of this material and related documentation
 * without an express license agreement from NVIDIA CORPORATION or
 * its affiliates is strictly prohibited.
 */}}

{{- /*
Fail-closed state validation. Helmfile loads _*.tpl files next to the helmfile
automatically. helmfile.yaml.gotmpl runs validate.environment, validate.schema, then include
"validate" (dict "StateValues" $v "Environment" $environment), all before it builds the release
graph. validate.schema owns the shape of the core state: every key, type, enum and range is in
helmfile/state.schema.json. The rules here span keys or environments; the charts own their
values' other rules.
*/ -}}
{{- /* Helmfile rejects an -e name that helmfile.yaml.gotmpl does not declare, and runs without
-e as the undeclared environment default. Every declared name other than local gets the secure
checks in validate. */ -}}
{{- define "validate.environment" -}}
{{- if has (.Environment.Name | default "") (list "" "default") }}{{ fail "choose an environment: -e local, -e dev with --state-values-file, or -e NAME for an environment declared in helmfile.yaml.gotmpl" }}{{ end -}}
{{- end -}}

{{- /* Helm's schema output (scripts/nro_helm/schema.py) as findings: .out.findings holds
one dict {path, reason} per "- at '<path>': <reason>" line. A failed anyOf, oneOf or similar
keyword nests its reasons one indent deeper, so only the innermost lines are kept, since the
outer line only introduces them. An empty path is "/". validate.schema uses it. Args: output,
out. */ -}}
{{- define "schema.findings" -}}
{{- $at := `^(\s*)- at '([^']*)': (.*)$` -}}
{{- $lines := list -}}
{{- range $line := splitList "\n" .output -}}
{{- if trim $line }}{{ $lines = append $lines $line }}{{ end -}}
{{- end -}}
{{- $findings := list -}}
{{- range $index, $line := $lines -}}
{{- if regexMatch $at $line -}}
{{- $next := "" -}}
{{- if lt (add1 $index) (len $lines) }}{{ $next = index $lines (add1 $index) }}{{ end -}}
{{- if not (and (regexMatch $at $next) (gt (len (regexReplaceAll $at $next "${1}")) (len (regexReplaceAll $at $line "${1}")))) -}}
{{- $findings = append $findings (dict "path" (regexReplaceAll $at $line "${2}" | default "/") "reason" (regexReplaceAll $at $line "${3}")) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $_ := set .out "findings" $findings -}}
{{- end -}}

{{- /* Fails on a number JSON cannot hold (YAML .nan, .inf), naming its state path: the schema
check hands the state to Helm as JSON. Args: value, path (a JSON pointer). */ -}}
{{- define "validate.finite" -}}
{{- if kindIs "map" .value -}}
{{- range $key, $child := .value }}{{ include "validate.finite" (dict "value" $child "path" (printf "%s/%s" $.path $key)) }}{{ end -}}
{{- else if kindIs "slice" .value -}}
{{- range $index, $child := .value }}{{ include "validate.finite" (dict "value" $child "path" (printf "%s/%d" $.path $index)) }}{{ end -}}
{{- else if and (kindIs "float64" .value) (or (ne .value .value) (gt .value 1.7976931348623157e308) (lt .value -1.7976931348623157e308)) -}}
{{- fail (printf "state: at '%s': %v is not a JSON number; write a finite number, or quote it to make it a string (helmfile/state.schema.json)" .path .value) -}}
{{- end -}}
{{- end -}}

{{- /* Checks the merged state against helmfile/state.schema.json in one Helm run
(scripts/nro_helm/schema.py) and fails with every finding,
sorted, each naming its state path. An unknown key also lists the keys allowed there. The
script runs HELMFILE_HELM_BINARY, or helm from PATH: Helmfile passes --helm-binary to its own
Helm calls only. Args: values. */ -}}
{{- define "validate.schema" -}}
{{- $coreValues := dict -}}
{{- range $key, $value := .values -}}
{{- $_ := set $coreValues $key $value -}}
{{- include "validate.finite" (dict "value" $value "path" (printf "/%s" $key)) -}}
{{- end -}}
{{- $schema := readFile "state.schema.json" | fromJson -}}
{{- $output := exec "python3" (list "-I" "../scripts" "extension-schema-check") (printf "%s\n%s\n" (mustToJson $schema) (mustToJson $coreValues)) -}}
{{- if trim $output -}}
{{- $report := dict -}}
{{- include "schema.findings" (dict "output" $output "out" $report) -}}
{{- $messages := list -}}
{{- range $finding := $report.findings -}}
{{- $reason := $finding.reason -}}
{{- if regexMatch `^additional properties .* not allowed$` $reason -}}
{{- $allowed := dict -}}
{{- include "validate.schemaKeys" (dict "schema" $schema "path" $finding.path "out" $allowed) -}}
{{- $reason = printf "%s; the keys are %s" $reason $allowed.list -}}
{{- end -}}
{{- $messages = append $messages (printf "state: at '%s': %s (helmfile/state.schema.json)" $finding.path $reason) -}}
{{- end -}}
{{- if not $messages -}}
{{- $messages = list (printf "state: helmfile/state.schema.json: %s" (trim $output)) -}}
{{- end -}}
{{- fail (join "\n" (sortAlpha $messages)) -}}
{{- end -}}
{{- end -}}

{{- /* Sets .out.list to the property names the schema allows at a state path, as "a, b and
c". Args: schema, path (a JSON pointer such as /postgresql), out. */ -}}
{{- define "validate.schemaKeys" -}}
{{- $node := .schema -}}
{{- range $segment := splitList "/" (trimPrefix "/" .path) -}}
{{- if $segment -}}
{{- $properties := index $node "properties" | default dict -}}
{{- if hasKey $properties $segment -}}
{{- $node = index $properties $segment -}}
{{- else -}}
{{- $node = index $node "items" | default dict -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $names := keys (index $node "properties" | default dict) | sortAlpha -}}
{{- $list := join ", " (initial $names) -}}
{{- if gt (len $names) 1 }}{{ $list = printf "%s and %s" $list (last $names) }}{{ else }}{{ $list = join "" $names }}{{ end -}}
{{- $_ := set .out "list" $list -}}
{{- end -}}

{{- /* Fails on any string in the state that still holds an example placeholder (REPLACE_ME,
as in state-values/dev.example.yaml). The value is not echoed. Args: value, path. */ -}}
{{- define "validate.placeholders" -}}
{{- if kindIs "map" .value -}}
{{- range $key, $child := .value -}}
{{- include "validate.placeholders" (dict "value" $child "path" (printf "%s.%s" $.path $key)) -}}
{{- end -}}
{{- else if kindIs "slice" .value -}}
{{- range $index, $child := .value -}}
{{- include "validate.placeholders" (dict "value" $child "path" (printf "%s[%d]" $.path $index)) -}}
{{- end -}}
{{- else if and (kindIs "string" .value) (contains "REPLACE_ME" .value) -}}
{{- fail (printf "%s still holds a REPLACE_ME placeholder from the example state file; replace it with this deployment's value" .path) -}}
{{- end -}}
{{- end -}}

{{- /* remediation-orchestrator chart values the stack sets from top-level state
(values/remediation-orchestrator.yaml.gotmpl) or owns, each with the message a passthrough
setting of it fails with. A path is rejected when the passthrough has it, even as null. The
rest of the passthrough stays open, including the tunables the values template also sets:
fullnameOverride, database.poolMaxConnections, temporal.uiUrl and temporal.ui.
tests/validate.py checks every value the template sets against this list. */ -}}
{{- define "validate.nroOwned" -}}
image: "Set image at the top level, not under remediation-orchestrator: the NVIDIA Remediation Orchestrator and database migration job must use the same image."
imagePullSecrets: "Set imagePullSecrets at the top level, not under remediation-orchestrator: the bootstrap Jobs and the managed releases pull with the top-level list, and the NVIDIA Remediation Orchestrator must too."
environmentId: "Set environmentId at the top level, not under remediation-orchestrator: the stack writes the top-level value to the chart, and a second one here would replace it unseen."
publicUrl: "Set publicUrl at the top level, not under remediation-orchestrator: state validation requires and checks it there, and the chart derives MAESTRO_HOST, the OAuth callback and the Dex issuer from it."
auth: "Set auth at the top level, not under remediation-orchestrator: authentication and development settings must pass environment validation."
development: "Set development at the top level, not under remediation-orchestrator: authentication and development settings must pass environment validation."
config: "Set config at the top level, not under remediation-orchestrator: the stack writes the top-level config to the chart, and a second copy here would replace parts of it unseen."
telemetry: "Set telemetry at the top level, not under remediation-orchestrator: the stack points the NVIDIA Remediation Orchestrator at the collector telemetry.collector selects and checks external endpoints there."
extensions: "remediation-orchestrator.extensions is reserved for the Helmfile extension loader, which this stack does not include; it cannot be set through the passthrough."
database.existingSecret: "Set database.existingSecret at the top level, not under remediation-orchestrator: the bootstrap Jobs prepare the database and Temporal namespace that the top-level settings name, and the NVIDIA Remediation Orchestrator must connect to the same ones."
database.connectionStringKey: "Set database.connectionStringKey at the top level, not under remediation-orchestrator: the bootstrap Jobs prepare the database and Temporal namespace that the top-level settings name, and the NVIDIA Remediation Orchestrator must connect to the same ones."
database.migrateOnStartup: "remediation-orchestrator.database.migrateOnStartup is not supported by the Helmfile stack: the nro-bootstrap migration Job migrates the schema before NRO starts; remove the key."
temporal.address: "Set temporal.address at the top level, not under remediation-orchestrator: the bootstrap Jobs prepare the database and Temporal namespace that the top-level settings name, and the NVIDIA Remediation Orchestrator must connect to the same ones."
temporal.namespace: "Set temporal.namespace at the top level, not under remediation-orchestrator: the bootstrap Jobs prepare the database and Temporal namespace that the top-level settings name, and the NVIDIA Remediation Orchestrator must connect to the same ones."
temporal.auth: "Set temporal.auth at the top level, not under remediation-orchestrator: the bootstrap Jobs prepare the database and Temporal namespace that the top-level settings name, and the NVIDIA Remediation Orchestrator must connect to the same ones."
{{- end -}}

{{- define "validate" -}}
{{- $v := .StateValues -}}
{{- $local := eq .Environment.Name "local" -}}
{{- /* Placeholders first, so an unedited example names the value to replace. */ -}}
{{- if not $local -}}
{{- /* $v is a pointer to the state map, which kindIs does not see as a map; range dereferences it. */ -}}
{{- range $key, $value := $v -}}
{{- include "validate.placeholders" (dict "value" $value "path" $key) -}}
{{- end -}}
{{- end -}}
{{- /* The schema has checked that the passthrough, and its database and temporal, are maps. */ -}}
{{- $passthrough := index $v "remediation-orchestrator" -}}
{{- $owned := list -}}
{{- range $path, $message := include "validate.nroOwned" . | fromYaml -}}
{{- $node := $passthrough -}}
{{- $present := true -}}
{{- range $segment := splitList "." $path -}}
{{- if and $present (kindIs "map" $node) (hasKey $node $segment) }}{{ $node = index $node $segment }}{{ else }}{{ $present = false }}{{ end -}}
{{- end -}}
{{- if $present }}{{ $owned = append $owned $message }}{{ end -}}
{{- end -}}
{{- if $owned }}{{ fail (join "\n" $owned) }}{{ end -}}
{{- if not $v.namespace }}{{ fail "namespace is required; pass --state-values-file" }}{{ end -}}
{{- /* Kubernetes names used in hook arguments. The operator chart truncates its fullname
to 63 characters, so enforce that limit before the installed name and gate can diverge.
An empty operator namespace would install into the kube context's default namespace. */ -}}
{{- range $key, $value := dict "namespace" $v.namespace "cnpg.operatorNamespace" $v.cnpg.operatorNamespace "cnpg.operatorDeployment" $v.cnpg.operatorDeployment -}}
{{- if not (and (le (len $value) 63) (regexMatch `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` $value)) }}{{ fail (printf "%s must be a lowercase DNS label of at most 63 characters (got %q)" $key $value) }}{{ end -}}
{{- end -}}
{{- if not $v.temporal.namespace }}{{ fail "temporal.namespace is required: the Temporal namespace NVIDIA Remediation Orchestrator uses, which the bootstrap Job creates or verifies; give each installation its own on a shared Temporal server" }}{{ end -}}
{{- if not $v.publicUrl }}{{ fail "publicUrl is required: the browser-facing origin as scheme://host[:port], for example https://nro.example.org" }}{{ end -}}
{{- if and (not $local) (or $v.development.allowUnauthenticated (eq $v.auth.mode "developmentNone")) }}{{ fail (printf "auth.mode=developmentNone and development.allowUnauthenticated: true are accepted only with -e local (got auth.mode=%s, development.allowUnauthenticated=%v); for -e %s set auth.mode to dex, nvproxy, teleport or oidcProxy and development.allowUnauthenticated to false" $v.auth.mode $v.development.allowUnauthenticated .Environment.Name) }}{{ end -}}
{{- if and (not $local) $v.development.allowInsecureHttp }}{{ fail "development.allowInsecureHttp is permitted only in local" }}{{ end -}}
{{- /* Every image the state supplies, in the forms values/_images.tpl defines, before a values
template or a hook reads it. cnpg.expectedImage reaches the CNPG gate's hook arguments, which
Helmfile templates again at sync, so its form is checked whatever cnpg.install says. */ -}}
{{- $images := readFile "values/_images.tpl" -}}
{{- $check := printf "%s\n{{- include \"image.check\" . -}}" $images -}}
{{- if not $v.cnpg.expectedImage }}{{ fail "cnpg.expectedImage is required" }}{{ end -}}
{{- if $v.cnpg.install -}}
{{- $tagged := trim (tpl (printf "%s\n{{- include \"taggedImage.pattern\" . -}}" $images) dict) -}}
{{- if not (regexMatch $tagged $v.cnpg.expectedImage) }}{{ fail (printf "cnpg.expectedImage must be repository:tag when cnpg.install is true: the operator chart installs the image by repository and tag (registry ports are supported, digest references are not); got %s" $v.cnpg.expectedImage) }}{{ end -}}
{{- else -}}
{{- /* The gate compares the running operator's image string, which may be a digest reference. */ -}}
{{- $_ := tpl $check (dict "ref" $v.cnpg.expectedImage "name" "cnpg.expectedImage") -}}
{{- end -}}
{{- $_ := tpl $check (dict "ref" $v.postgresql.image "name" "postgresql.image") -}}
{{- if or (eq $v.database.mode "managed") (eq $v.temporal.mode "managed") -}}
{{- /* CNPG derives the PostgreSQL version from the tag, including when an image digest pins it. */ -}}
{{- $reference := first (splitList "@" $v.postgresql.image) -}}
{{- $tagged := trim (tpl (printf "%s\n{{- include \"taggedImage.pattern\" . -}}" $images) dict) -}}
{{- if not (regexMatch $tagged $reference) }}{{ fail "postgresql.image must include a PostgreSQL version tag when database.mode or temporal.mode is managed; CNPG cannot determine the version from a digest-only image (use repository:16 or repository:16@sha256:<digest>)" }}{{ end -}}
{{- $tag := regexFind "[^:]+$" $reference -}}
{{- $version := regexFind `^([0-9]\.?)+` $tag -}}
{{- $parts := splitList "." $version -}}
{{- $versionOK := regexMatch `^[0-9]+$` (first $parts) -}}
{{- if gt (len $parts) 1 }}{{ $versionOK = and $versionOK (regexMatch `^[0-9]+$` (index $parts 1)) }}{{ end -}}
{{- if not $versionOK }}{{ fail "postgresql.image tag must start with a PostgreSQL version when database.mode or temporal.mode is managed (for example 16, 16.6-bookworm or 17beta1); latest and unversioned tags are not accepted by CNPG" }}{{ end -}}
{{- end -}}
{{- range $key, $ref := $v.upstreamImages -}}
{{- if $ref }}{{ $_ := tpl $check (dict "ref" $ref "name" (printf "upstreamImages.%s" $key)) }}{{ end -}}
{{- end -}}
{{- /* The NRO chart owns the auth rules that read only its values (the Dex and Teleport keys,
site administrators, allowEmptySiteAdminGroups), so they report on template, diff and sync. */ -}}
{{- /* Deadlines. Helm waits readiness.timeoutSeconds for each release, the bootstrap Jobs
included, and starts its clock before the Job's own. The bootstrap chart keeps 60 seconds of
each Job for the migration after its readiness init container
(readiness.migrationHeadroomSeconds, which state does not set). */ -}}
{{- $gate := int $v.readiness.timeoutSeconds -}}
{{- $jobDeadline := int $v.bootstrap.jobs.activeDeadlineSeconds -}}
{{- $jobReadiness := int $v.bootstrap.readiness.timeoutSeconds -}}
{{- if le $gate $jobDeadline }}{{ fail (printf "readiness.timeoutSeconds (%d) must be greater than bootstrap.jobs.activeDeadlineSeconds (%d): Helm starts waiting before the Job's own deadline starts, so it would stop waiting first and hide the Job's failure; raise readiness.timeoutSeconds or lower bootstrap.jobs.activeDeadlineSeconds" $gate $jobDeadline) }}{{ end -}}
{{- if ge (add $jobReadiness 60) $jobDeadline }}{{ fail (printf "bootstrap.readiness.timeoutSeconds plus 60 seconds for the migration must be less than bootstrap.jobs.activeDeadlineSeconds (%d + 60 >= %d); lower bootstrap.readiness.timeoutSeconds or raise bootstrap.jobs.activeDeadlineSeconds" $jobReadiness $jobDeadline) }}{{ end -}}
{{- include "validate.datastores" $v -}}
{{- end -}}

{{- /* Data store modes across keys. $ is the state; the schema has checked every kind and
enum, and a null endpoint, address or Secret counts as empty. */ -}}
{{- define "validate.datastores" -}}
{{- $dbExternal := eq $.database.mode "external" -}}
{{- $temporalExternal := eq $.temporal.mode "external" -}}
{{- $dbSecret := $.database.existingSecret | default "" -}}
{{- $address := $.temporal.address | default "" -}}
{{- $hostPort := `^[A-Za-z0-9.-]+:[0-9]{1,5}$` -}}

{{- if and $dbExternal (not $dbSecret) }}{{ fail "database.mode=external requires database.existingSecret: an existing Secret in the namespace holding the connection string under database.connectionStringKey" }}{{ end -}}
{{- if and (not $dbExternal) $dbSecret }}{{ fail "database.existingSecret is used only with database.mode=external; the managed database creates nro-db-app" }}{{ end -}}
{{- if not $.database.connectionStringKey }}{{ fail "database.connectionStringKey must be a non-empty string" }}{{ end -}}
{{- if and (not $dbExternal) (ne $.database.connectionStringKey "uri") }}{{ fail "database.connectionStringKey must be uri with database.mode=managed; CNPG stores the connection string under uri" }}{{ end -}}

{{- if $temporalExternal -}}
{{- if not $address }}{{ fail "temporal.mode=external requires temporal.address as host:port, e.g. temporal-frontend.temporal.svc:7233" }}{{ end -}}
{{- if not (regexMatch $hostPort $address) }}{{ fail (printf "temporal.address must be host:port without a scheme or path (got %s)" $address) }}{{ end -}}
{{- if $.temporal.web }}{{ fail "temporal.web deploys the managed Temporal UI; with temporal.mode=external set temporal.web: false and point temporal.uiUrl at the existing UI" }}{{ end -}}
{{- else if $address -}}
{{- fail "temporal.address is used only with temporal.mode=external; the managed server is nro-temporal-frontend" -}}
{{- end -}}
{{- /* Without the bootstrap Temporal Job nothing creates the namespace or search attributes:
whoever runs the external server prepares them. The migration Job and the database gate still run. */ -}}
{{- if not $.temporal.bootstrapJob -}}
{{- if not $temporalExternal }}{{ fail "temporal.bootstrapJob: false requires temporal.mode=external: the managed Temporal server starts empty, and the bootstrap Temporal Job creates its namespace and search attributes" }}{{ end -}}
{{- if eq $.temporal.management "manage" }}{{ fail "temporal.management=manage requires temporal.bootstrapJob: true: the bootstrap Temporal Job is what creates a missing namespace and search attributes, so with it off nothing would; prepare them on the Temporal server and set temporal.management: verify" }}{{ end -}}
{{- end -}}
{{- $authMode := $.temporal.auth.mode -}}
{{- if ne $authMode "none" -}}
{{- if not $temporalExternal -}}
{{- fail "temporal.auth is used only with temporal.mode=external; the managed server accepts no credentials" -}}
{{- end -}}
{{- if not (index (index $.temporal.auth $authMode) "existingSecret") }}{{ fail (printf "temporal.auth.mode=%s requires temporal.auth.%s.existingSecret" $authMode $authMode) }}{{ end -}}
{{- end -}}

{{- $endpoints := dict "metricsEndpoint" ($.telemetry.metricsEndpoint | default "") "tracesEndpoint" ($.telemetry.tracesEndpoint | default "") -}}
{{- if eq $.telemetry.collector "external" -}}
{{- range $name, $endpoint := $endpoints -}}
{{- if and $endpoint (not (regexMatch $hostPort $endpoint)) }}{{ fail (printf "telemetry.%s must be an OTLP/HTTP host:port (got %s)" $name $endpoint) }}{{ end -}}
{{- end -}}
{{- if not (or $endpoints.metricsEndpoint $endpoints.tracesEndpoint) }}{{ fail "telemetry.collector=external requires telemetry.metricsEndpoint or telemetry.tracesEndpoint" }}{{ end -}}
{{- else if or $endpoints.metricsEndpoint $endpoints.tracesEndpoint -}}
{{- fail "telemetry endpoints are used only with telemetry.collector=external" -}}
{{- end -}}

{{- if and $.cnpg.install $dbExternal $temporalExternal }}{{ fail "cnpg.install: true installs the operator for managed databases, but database.mode and temporal.mode are both external" }}{{ end -}}
{{- end -}}
