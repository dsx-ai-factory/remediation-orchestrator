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

{{/* Repeat these in every proxied location: proxy_set_header is inherited only
when a location declares no proxy_set_header directives of its own. */}}
{{- define "remediation-orchestrator.nginx.forwardHeaders" -}}
proxy_set_header Host $http_host;
proxy_set_header X-Real-IP $remote_addr;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Forwarded-Proto $scheme;
proxy_set_header X-Forwarded-Host $http_host;
{{- end -}}

{{/*
nginx.conf for the optional Temporal UI proxy. Takes the root context.
/temporal/ is gated by a subrequest to NVIDIA Remediation Orchestrator's /internal/authz/temporal
(204 allow, 401 unauthenticated, 403 forbidden); everything else goes to NVIDIA Remediation Orchestrator.
The endpoint is assumed to exist in the NVIDIA Remediation Orchestrator binary.
There is no free-form nginx input: a location or satisfy directive in this server block
could take /temporal/ requests away from the authorization subrequest.
*/}}
{{- define "remediation-orchestrator.nginx.config" -}}
{{- $remediationOrchestrator := printf "http://%s:%v" (include "remediation-orchestrator.fullname" .) .Values.service.port -}}
{{- $ui := printf "http://%s:%v" .Values.temporal.ui.service .Values.temporal.ui.port -}}
{{- $proxy := .Values.temporal.uiProxy -}}
pid /tmp/nginx.pid;
worker_processes auto;
error_log /dev/stderr;

events {
  worker_connections 1024;
}

http {
  access_log /dev/stdout;
  client_body_temp_path /tmp/client_body;
  proxy_temp_path /tmp/proxy;
  fastcgi_temp_path /tmp/fastcgi;
  uwsgi_temp_path /tmp/uwsgi;
  scgi_temp_path /tmp/scgi;

  map $http_upgrade $connection_upgrade {
    default upgrade;
    ""      close;
  }

  server {
    listen 8080;
    # nginx-generated redirects keep the browser's scheme, host and port: an
    # absolute one would name this listener (http, port 8080) behind TLS termination.
    absolute_redirect off;

    client_max_body_size 100m;
    large_client_header_buffers 4 16k;

    proxy_http_version 1.1;
    {{- include "remediation-orchestrator.nginx.forwardHeaders" . | nindent 4 }}

    # Served by nginx itself so probes do not depend on NVIDIA Remediation Orchestrator.
    location = /nginx-health {
      access_log off;
      default_type text/plain;
      return 200 "ok\n";
    }

    location = /_remediation_orchestrator_temporal_authz {
      internal;
      proxy_method GET;
      proxy_pass {{ $remediationOrchestrator }}/internal/authz/temporal;
      proxy_pass_request_body off;
      {{- include "remediation-orchestrator.nginx.forwardHeaders" . | nindent 6 }}
      proxy_set_header Content-Length "";
      proxy_set_header X-Original-URI $request_uri;
      proxy_set_header Cookie $http_cookie;
      proxy_set_header Authorization $http_authorization;
{{- if eq .Values.auth.mode "teleport" }}
      proxy_set_header Teleport-Jwt-Assertion $http_teleport_jwt_assertion;
{{- end }}
    }

    # A deliberate relative redirect for the slashless path, keeping the query.
    location = /temporal {
      return 301 /temporal/$is_args$args;
    }

    # The Temporal UI must run with TEMPORAL_UI_PUBLIC_PATH=/temporal, so the
    # /temporal/ prefix is kept on the upstream path.
    location /temporal/ {
      auth_request /_remediation_orchestrator_temporal_authz;
      proxy_pass {{ $ui }};
      {{- include "remediation-orchestrator.nginx.forwardHeaders" . | nindent 6 }}
      proxy_set_header Upgrade $http_upgrade;
      proxy_set_header Connection $connection_upgrade;
    }

    # NRO's internal API and its metrics stay off the public side of the proxy.
    location /internal/ {
      return 404;
    }

    location = /metrics {
      return 404;
    }

    location / {
      proxy_pass {{ $remediationOrchestrator }};
      {{- include "remediation-orchestrator.nginx.forwardHeaders" . | nindent 6 }}
      proxy_set_header Upgrade $http_upgrade;
      proxy_set_header Connection $connection_upgrade;
    }
  }
}
{{- end -}}
