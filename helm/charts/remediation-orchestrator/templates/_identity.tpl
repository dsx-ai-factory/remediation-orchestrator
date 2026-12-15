{{/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */}}

{{/*
Identity helpers kept usable by Helmfile's template engine for a Helmfile extension loader,
which this module's Helmfile does not include; the stack tests check this compatibility.
Use only functions present in both Helm and Helmfile (default, eq, trunc, trimSuffix, contains,
printf, quote, include). Do not add defines here; put new helpers in _helpers.tpl.
*/}}

{{- define "remediation-orchestrator.name" -}}
{{/* Changing the registry package name must not change immutable workload selectors. */}}
{{- $name := .Chart.Name -}}
{{- if eq $name "remediation-orchestrator-chart" -}}
{{- $name = "remediation-orchestrator" -}}
{{- end -}}
{{- default $name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Fullname is capped at 50 characters so "-config", "-nginx" and "-test-status" suffixes fit in 63. */}}
{{- define "remediation-orchestrator.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 50 | trimSuffix "-" -}}
{{- else if contains (include "remediation-orchestrator.name" .) .Release.Name -}}
{{- .Release.Name | trunc 50 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name (include "remediation-orchestrator.name" .) | trunc 50 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* Selector labels for one component. Takes dict "root" . "component" "x". */}}
{{- define "remediation-orchestrator.componentSelectorLabels" -}}
app.kubernetes.io/name: {{ include "remediation-orchestrator.name" .root | quote }}
app.kubernetes.io/instance: {{ .root.Release.Name | quote }}
app.kubernetes.io/component: {{ .component | quote }}
{{- end -}}

{{/* remediation-orchestrator server labels. Take the root context. */}}
{{- define "remediation-orchestrator.selectorLabels" -}}
{{- include "remediation-orchestrator.componentSelectorLabels" (dict "root" . "component" "remediation-orchestrator") -}}
{{- end -}}
