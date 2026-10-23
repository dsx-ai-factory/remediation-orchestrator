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
Presync gate arguments for wait-for-postgresql, shared by every release that waits on a
managed database. Helmfile loads _*.tpl files next to the helmfile automatically. Unlike the
defines in _extensions.tpl, these emit text: a YAML list for an args key, included with nindent.
Args: namespace and timeout, both already quoted. Helmfile renders hook arguments as Go
templates again when the hook fires, so these take only a namespace that validate checked as a
DNS label and a timeout rendered through int ("Hook arguments" in helmfile.yaml.gotmpl). The
last argument stays a deferred template so Helmfile resolves the kube context per release at
sync time. Hook processes inherit KUBECONFIG; native Helmfile's --kubeconfig flag
is not exposed to them, so select the kubeconfig through KUBECONFIG.
*/ -}}

{{- define "gates.nroDbArgs" -}}
- -I
- ../scripts
- wait-for-postgresql
- {{ .namespace }}          # namespace
- nro-db                    # CNPG cluster
- nro-db-app                # credentials Secret
- remediation-orchestrator  # database
- remediation-orchestrator  # owner
- {{ .timeout }}            # deadline, seconds
- ""                        # no additional database
- '{{`{{ or .Release.KubeContext .Environment.KubeContext (env "HELM_KUBECONTEXT") }}`}}'
{{- end -}}

{{- define "gates.temporalDbArgs" -}}
- -I
- ../scripts
- wait-for-postgresql
- {{ .namespace }}     # namespace
- nro-temporal-db      # CNPG cluster
- nro-temporal-db-app  # credentials Secret
- temporal             # database
- temporal             # owner
- {{ .timeout }}       # deadline, seconds
- temporal_visibility  # additional database
- '{{`{{ or .Release.KubeContext .Environment.KubeContext (env "HELM_KUBECONTEXT") }}`}}'
{{- end -}}
