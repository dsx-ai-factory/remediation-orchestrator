{{/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */}}

{{- define "remediation-orchestrator-bootstrap.dbEnv" -}}
- name: MAESTRO_DB_CONNECTION_STRING
  valueFrom:
    secretKeyRef:
      name: {{ default .Values.database.existingSecret .Values.migrations.existingSecret | quote }}
      key: {{ ternary .Values.migrations.connectionStringKey .Values.database.connectionStringKey (not (empty .Values.migrations.existingSecret)) | quote }}
{{- end -}}
{{- /* Inputs of files/temporal-prerequisites.sh. The Temporal CLI reads the TLS and API-key settings itself. */ -}}
{{- define "remediation-orchestrator-bootstrap.temporalJobEnv" -}}
{{- $temporal := .Values.temporal -}}
{{- $auth := $temporal.auth -}}
- name: HOME
  value: /tmp
- name: MODE
  value: {{ $temporal.management | quote }}
- name: TEMPORAL_ADDRESS
  value: {{ $temporal.address | quote }}
- name: TEMPORAL_NAMESPACE
  value: {{ $temporal.namespace | quote }}
- name: NAMESPACE_RETENTION
  value: {{ $temporal.namespaceRetention | quote }}
- name: TIMEOUT_SECONDS
  value: {{ .Values.readiness.timeoutSeconds | quote }}
- name: INTERVAL_SECONDS
  value: {{ .Values.readiness.intervalSeconds | quote }}
- name: COMMAND_TIMEOUT_SECONDS
  value: {{ $temporal.commandTimeoutSeconds | quote }}
- name: TEMPORAL_TLS
  value: {{ ne $auth.mode "none" | toString | quote }}
{{- if eq $auth.mode "mtls" }}
- name: TEMPORAL_TLS_CLIENT_CERT_PATH
  value: "/temporal-tls/client.crt"
- name: TEMPORAL_TLS_CLIENT_KEY_PATH
  value: "/temporal-tls/client.key"
{{- if $auth.mtls.caKey }}
- name: TEMPORAL_TLS_SERVER_CA_CERT_PATH
  value: "/temporal-tls/ca.crt"
{{- end }}
{{- with $auth.mtls.serverName }}
- name: TEMPORAL_TLS_SERVER_NAME
  value: {{ . | quote }}
{{- end }}
{{- else if eq $auth.mode "apiKey" }}
- name: TEMPORAL_API_KEY
  valueFrom:
    secretKeyRef:
      name: {{ $auth.apiKey.existingSecret | quote }}
      key: {{ $auth.apiKey.key | quote }}
{{- end }}
{{- end -}}
{{- /* Mounts of the main and init containers. Takes dict "root" . "temporal" bool. */ -}}
{{- define "remediation-orchestrator-bootstrap.volumeMounts" -}}
- name: tmp
  mountPath: /tmp
{{- if not .temporal }}
{{- with .root.Values.migrations.extraVolumeMounts }}
{{ toYaml . }}
{{- end }}
{{- end }}
{{- if and .temporal (eq .root.Values.temporal.auth.mode "mtls") }}
- name: temporal-tls
  mountPath: /temporal-tls
  readOnly: true
{{- end }}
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
    {{- if and (not $temporal) $root.Values.readiness.enabled }}
    initContainers:
      {{- include "remediation-orchestrator-bootstrap.waitPostgres" $root | nindent 6 }}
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
        command: ["/bin/sh"]
        args:
          - "-c"
          - {{ $root.Files.Get "files/temporal-prerequisites.sh" | quote }}
        env:
          {{- include "remediation-orchestrator-bootstrap.temporalJobEnv" $root | nindent 10 }}
        {{- else }}
        command: [/bin/remediation-orchestrator]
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
