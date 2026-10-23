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

{{- define "remediation-orchestrator-bootstrap.dbEnv" -}}
- name: MAESTRO_DB_CONNECTION_STRING
  valueFrom:
    secretKeyRef:
      name: {{ default .Values.database.existingSecret .Values.migrations.existingSecret | quote }}
      key: {{ ternary .Values.migrations.connectionStringKey .Values.database.connectionStringKey (not (empty .Values.migrations.existingSecret)) | quote }}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.temporalEnv" -}}
- name: HOME
  value: /tmp
- name: TEMPORAL_ADDRESS
  value: {{ .Values.temporal.address | quote }}
- name: TEMPORAL_NAMESPACE
  value: {{ .Values.temporal.namespace | quote }}
- name: AUTH_MODE
  value: {{ .Values.temporal.auth.mode | quote }}
- name: TLS_CA_KEY
  value: {{ .Values.temporal.auth.mtls.caKey | quote }}
- name: TLS_SERVER_NAME
  value: {{ .Values.temporal.auth.mtls.serverName | quote }}
- name: NAMESPACE_MODE
  value: {{ .Values.temporal.namespaceManagement.mode | quote }}
- name: NAMESPACE_RETENTION
  value: {{ .Values.temporal.namespaceManagement.retention | quote }}
- name: ATTRIBUTES_MODE
  value: {{ .Values.temporal.searchAttributes.mode | quote }}
- name: RETRY_ATTEMPTS
  value: {{ .Values.temporal.retry.attempts | quote }}
- name: RETRY_DELAY_SECONDS
  value: {{ .Values.temporal.retry.delaySeconds | quote }}
- name: COMMAND_TIMEOUT
  value: {{ .Values.temporal.retry.commandTimeout | quote }}
{{- if eq .Values.temporal.auth.mode "apiKey" }}
- name: TEMPORAL_API_KEY
  valueFrom:
    secretKeyRef:
      name: {{ .Values.temporal.auth.apiKey.existingSecret | quote }}
      key: {{ .Values.temporal.auth.apiKey.key | quote }}
{{- end }}
{{- end -}}
{{- /* Mounts shared by the main and init containers. Takes dict "root" . "temporal" bool. */ -}}
{{- define "remediation-orchestrator-bootstrap.volumeMounts" -}}
- name: tmp
  mountPath: /tmp
{{- if not .temporal }}
{{- with .root.Values.migrations.extraVolumeMounts }}
{{ toYaml . }}
{{- end }}
{{- end }}
{{- if .temporal }}
- name: nro-python
  mountPath: /opt/nro-python
  readOnly: true
{{- end }}
{{- if and .temporal (eq .root.Values.temporal.auth.mode "mtls") }}
- name: temporal-tls
  mountPath: /temporal-tls
  readOnly: true
{{- end }}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.taskCommand" -}}
{{- list "python3" "-I" "-B" "/opt/nro-python" . | toJson -}}
{{- end -}}

{{- define "remediation-orchestrator-bootstrap.waitPostgres" -}}
{{- $image := .Values.image -}}
- name: wait-postgres
  image: {{ include "remediation-orchestrator-bootstrap.image" $image | quote }}
  imagePullPolicy: {{ $image.pullPolicy }}
  command: ["/bin/database-ready"]
  args: {{ list "--wait-seconds" (toString .Values.readiness.timeoutSeconds) "--interval-seconds" (toString .Values.readiness.intervalSeconds) "--timeout-seconds" (toString .Values.readiness.attemptTimeoutSeconds) | toJson }}
  env:
    {{- include "remediation-orchestrator-bootstrap.dbEnv" . | nindent 4 }}
    {{- /* The Secret the connection string comes from, for the deadline message only. */}}
    - name: READINESS_SECRET_NAMESPACE
      value: {{ .Release.Namespace | quote }}
    - name: READINESS_SECRET_NAME
      value: {{ default .Values.database.existingSecret .Values.migrations.existingSecret | quote }}
    - name: READINESS_SECRET_KEY
      value: {{ ternary .Values.migrations.connectionStringKey .Values.database.connectionStringKey (not (empty .Values.migrations.existingSecret)) | quote }}
  securityContext:
    {{- toYaml .Values.securityContext | nindent 4 }}
  resources:
    requests:
      cpu: 10m
      memory: 32Mi
    limits:
      memory: 128Mi
  volumeMounts:
    {{- include "remediation-orchestrator-bootstrap.volumeMounts" (dict "root" . "temporal" false) | nindent 4 }}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.waitTemporal" -}}
{{- $image := .Values.adminTools.image -}}
- name: wait-temporal
  image: {{ include "remediation-orchestrator-bootstrap.image" $image | quote }}
  imagePullPolicy: {{ $image.pullPolicy }}
  command: {{ include "remediation-orchestrator-bootstrap.taskCommand" "wait-temporal" }}
  env:
    {{- include "remediation-orchestrator-bootstrap.temporalEnv" . | nindent 4 }}
    - name: READINESS_TIMEOUT_SECONDS
      value: {{ .Values.readiness.timeoutSeconds | quote }}
    - name: READINESS_INTERVAL_SECONDS
      value: {{ .Values.readiness.intervalSeconds | quote }}
  securityContext:
    {{- toYaml .Values.securityContext | nindent 4 }}
  resources:
    requests:
      cpu: 10m
      memory: 32Mi
    limits:
      memory: 256Mi
  volumeMounts:
    {{- include "remediation-orchestrator-bootstrap.volumeMounts" (dict "root" . "temporal" true) | nindent 4 }}
{{- end -}}
{{- define "remediation-orchestrator-bootstrap.spec" -}}
{{- $root := .root -}}
{{- $temporal := eq .component "temporal" -}}
{{- $image := $root.Values.image -}}
{{- if $temporal -}}{{- $image = $root.Values.adminTools.image -}}{{- end -}}
activeDeadlineSeconds: {{ $root.Values.jobs.activeDeadlineSeconds }}
backoffLimit: {{ $root.Values.jobs.backoffLimit }}
template:
  metadata:
    labels:
      {{- $podLabels := mergeOverwrite (deepCopy $root.Values.podLabels) (include "remediation-orchestrator-bootstrap.labels" $root | fromYaml) -}}
      {{- $_ := set $podLabels "app.kubernetes.io/component" .component -}}
      {{- toYaml $podLabels | nindent 6 }}
    annotations:
      {{- toYaml $root.Values.podAnnotations | nindent 6 }}
  spec:
    {{- include "remediation-orchestrator-bootstrap.podCommon" $root | nindent 4 }}
    {{- if $root.Values.readiness.enabled }}
    initContainers:
      {{- if $temporal }}
      {{- include "remediation-orchestrator-bootstrap.waitTemporal" $root | nindent 6 }}
      {{- else }}
      {{- include "remediation-orchestrator-bootstrap.waitPostgres" $root | nindent 6 }}
      {{- end }}
    {{- end }}
    containers:
      - name: {{ .component }}
        image: {{ include "remediation-orchestrator-bootstrap.image" $image | quote }}
        imagePullPolicy: {{ $image.pullPolicy }}
        securityContext:
          {{- toYaml $root.Values.securityContext | nindent 10 }}
        resources:
          {{- toYaml $root.Values.resources | nindent 10 }}
        {{- if $temporal }}
        command: {{ include "remediation-orchestrator-bootstrap.taskCommand" "temporal-prerequisites" }}
        env:
          {{- include "remediation-orchestrator-bootstrap.temporalEnv" $root | nindent 10 }}
        {{- else }}
        command: [/bin/maestro]
        args: [migrate]
        env:
          {{- include "remediation-orchestrator-bootstrap.dbEnv" $root | nindent 10 }}
          - name: MAESTRO_USE_STRUCTURED_LOGGING
            value: "true"
        {{- end }}
        volumeMounts:
          {{- include "remediation-orchestrator-bootstrap.volumeMounts" (dict "root" $root "temporal" $temporal) | nindent 10 }}
    volumes:
      - name: tmp
        emptyDir: {}
      {{- if not $temporal }}
      {{- with $root.Values.migrations.extraVolumes }}
      {{- toYaml . | nindent 6 }}
      {{- end }}
      {{- end }}
      {{- if $temporal }}
      - name: nro-python
        configMap:
          name: {{ include "remediation-orchestrator-bootstrap.taskConfigMapName" $root }}
          defaultMode: 0444
          items:
            {{- range $path := include "remediation-orchestrator-bootstrap.taskPaths" $root | fromJsonArray }}
            - key: {{ base $path | quote }}
              path: {{ trimPrefix "files/nro-python/" $path | quote }}
            {{- end }}
      {{- end }}
      {{- if and $temporal (eq $root.Values.temporal.auth.mode "mtls") }}
      - name: temporal-tls
        secret:
          secretName: {{ $root.Values.temporal.auth.mtls.existingSecret | quote }}
          defaultMode: 0440
          items:
            - key: {{ $root.Values.temporal.auth.mtls.certKey | quote }}
              path: client.crt
            - key: {{ $root.Values.temporal.auth.mtls.keyKey | quote }}
              path: client.key
            {{- with $root.Values.temporal.auth.mtls.caKey }}
            - key: {{ . | quote }}
              path: ca.crt
            {{- end }}
      {{- end }}
{{- end -}}
