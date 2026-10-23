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

{{/*
Identity helpers shared with the Helmfile extension loader, which renders this file with
Helmfile's template engine to compute the extension Target (helmfile/_extensions.tpl).
Use only functions present in both Helm and Helmfile (default, trunc, trimSuffix, contains,
printf, quote, include). Do not add defines here; put new helpers in _helpers.tpl.
*/}}

{{- define "remediation-orchestrator.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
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
