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

{{/* Fullname is capped at 40 characters so "-migrate-<12 char hash>" and "-temporal-<hash>" fit in 63. */}}
{{- define "remediation-orchestrator-bootstrap.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 40 | trimSuffix "-" -}}
{{- else if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 40 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 40 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.labels" -}}
{{- $labels := deepCopy .Values.commonLabels -}}
{{- $_ := set $labels "app.kubernetes.io/name" .Chart.Name -}}
{{- $_ := set $labels "app.kubernetes.io/instance" .Release.Name -}}
{{- $_ := set $labels "app.kubernetes.io/managed-by" .Release.Service -}}
{{- $_ := set $labels "helm.sh/chart" (printf "%s-%s" .Chart.Name .Chart.Version) -}}
{{- toYaml $labels -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.serviceAccount" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "remediation-orchestrator-bootstrap.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- required "serviceAccount.name is required when serviceAccount.create=false" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.image" -}}
{{- if .digest -}}
{{- printf "%s@%s" .repository .digest -}}
{{- else -}}
{{- printf "%s:%s" .repository .tag -}}
{{- end -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.taskPaths" -}}
{{- $paths := list -}}
{{- range $path, $_ := .Files.Glob "files/nro-python/**" -}}
{{- if hasSuffix ".py" $path -}}
{{- $paths = append $paths $path -}}
{{- end -}}
{{- end -}}
{{- $paths | sortAlpha | toJson -}}
{{- end -}}
{{/* Flat ConfigMap keys also provide a deterministic filename-and-content hash. */}}
{{- define "remediation-orchestrator-bootstrap.taskData" -}}
{{- $data := dict -}}
{{- range $path := include "remediation-orchestrator-bootstrap.taskPaths" . | fromJsonArray -}}
{{- if hasKey $data (base $path) -}}{{- fail (printf "duplicate Python ConfigMap filename: %s" (base $path)) -}}{{- end -}}
{{- $_ := set $data (base $path) ($.Files.Get $path) -}}
{{- end -}}
{{- $data | toJson -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.taskConfigMapName" -}}
{{- printf "%s-tasks-%s" (include "remediation-orchestrator-bootstrap.fullname" .) (include "remediation-orchestrator-bootstrap.taskData" . | sha256sum | trunc 12) -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.validate" -}}
{{- range $annotations := list .Values.commonAnnotations .Values.podAnnotations .Values.serviceAccount.annotations -}}
{{- range $key, $_ := $annotations -}}
{{- if hasPrefix "helm.sh/hook" $key -}}{{- fail "Helm hook annotations are not permitted: bootstrap resources are ordinary release resources" -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- if and .Values.migrations.enabled .Values.readiness.enabled -}}
{{- $ready := .Values.readiness -}}
{{- $deadline := int .Values.jobs.activeDeadlineSeconds -}}
{{- if ge (add (int $ready.timeoutSeconds) (int $ready.migrationHeadroomSeconds)) $deadline -}}
{{- fail (printf "readiness.timeoutSeconds plus readiness.migrationHeadroomSeconds must be less than jobs.activeDeadlineSeconds (%d + %d >= %d)" (int $ready.timeoutSeconds) (int $ready.migrationHeadroomSeconds) $deadline) -}}
{{- end -}}
{{- if gt (int $ready.attemptTimeoutSeconds) (int $ready.timeoutSeconds) -}}
{{- fail (printf "readiness.attemptTimeoutSeconds must not exceed readiness.timeoutSeconds (%d > %d)" (int $ready.attemptTimeoutSeconds) (int $ready.timeoutSeconds)) -}}
{{- end -}}
{{- if gt (int $ready.intervalSeconds) (int $ready.timeoutSeconds) -}}
{{- fail (printf "readiness.intervalSeconds must not exceed readiness.timeoutSeconds (%d > %d)" (int $ready.intervalSeconds) (int $ready.timeoutSeconds)) -}}
{{- end -}}
{{- end -}}
{{- $volumeNames := dict -}}
{{- range .Values.migrations.extraVolumes -}}
{{- if or (has .name (list "tmp" "temporal-tls")) (hasKey $volumeNames .name) -}}
{{- fail (printf "migrations.extraVolumes name %s is reserved or duplicated" .name) -}}
{{- end -}}
{{- $_ := set $volumeNames .name true -}}
{{- end -}}
{{- $mountPaths := dict -}}
{{- range .Values.migrations.extraVolumeMounts -}}
{{- $mount := clean .mountPath -}}
{{- range $reserved := list "/tmp" "/temporal-tls" "/bin/maestro" "/bin/database-ready" -}}
{{- if or (eq $mount "/") (eq $mount $reserved) (hasPrefix (printf "%s/" $reserved) $mount) (hasPrefix (printf "%s/" $mount) $reserved) -}}
{{- fail (printf "migrations.extraVolumeMounts mountPath %s overlaps chart path %s" $mount $reserved) -}}
{{- end -}}
{{- end -}}
{{- if hasKey $mountPaths $mount -}}{{- fail (printf "migrations.extraVolumeMounts mountPath %s is duplicated" $mount) -}}{{- end -}}
{{- if not (hasKey $volumeNames .name) -}}{{- fail (printf "migrations.extraVolumeMounts references unknown migrations.extraVolumes name %s" .name) -}}{{- end -}}
{{- $_ := set $mountPaths $mount true -}}
{{- end -}}
{{- /* Temporal settings matter only to the Temporal Job. With it off the schema stops requiring
temporal.address and temporal.namespace, the auth rules do not apply, and manage modes are
rejected because nothing would act on them. */ -}}
{{- $temporal := .Values.temporal -}}
{{- if $temporal.job.enabled -}}
{{- $auth := $temporal.auth -}}
{{- if eq $auth.mode "apiKey" -}}
{{- if or (not $auth.apiKey.existingSecret) $auth.mtls.existingSecret $auth.mtls.caKey $auth.mtls.serverName -}}{{- fail "apiKey authentication requires apiKey.existingSecret and no mtls settings" -}}{{- end -}}
{{- else if eq $auth.mode "mtls" -}}
{{- if or (not $auth.mtls.existingSecret) $auth.apiKey.existingSecret -}}{{- fail "mtls authentication requires mtls.existingSecret and no apiKey.existingSecret" -}}{{- end -}}
{{- else -}}
{{- if or $auth.apiKey.existingSecret $auth.mtls.existingSecret $auth.mtls.caKey $auth.mtls.serverName -}}{{- fail "temporal.auth.mode=none cannot populate authentication settings" -}}{{- end -}}
{{- end -}}
{{- else -}}
{{- if eq $temporal.namespaceManagement.mode "manage" -}}{{- fail "temporal.namespaceManagement.mode=manage requires temporal.job.enabled=true: with the Temporal Job off nothing would manage the namespace; create it outside this chart and set the mode to verify" -}}{{- end -}}
{{- if eq $temporal.searchAttributes.mode "manage" -}}{{- fail "temporal.searchAttributes.mode=manage requires temporal.job.enabled=true: with the Temporal Job off nothing would manage the search attributes; register them outside this chart and set the mode to verify" -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.podCommon" -}}
serviceAccountName: {{ include "remediation-orchestrator-bootstrap.serviceAccount" . | quote }}
automountServiceAccountToken: false
restartPolicy: Never
securityContext:
  {{- toYaml .Values.podSecurityContext | nindent 2 }}
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.affinity }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.tolerations }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.topologySpreadConstraints }}
topologySpreadConstraints:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.priorityClassName }}
priorityClassName: {{ . | quote }}
{{- end }}
{{- end -}}
