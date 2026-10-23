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

{{/* An image name in the OCI reference grammar: path components of [a-z0-9] joined by
., _, __ or dashes, separated by /, with an optional :port after the first (registry)
component. No reference the stack accepts can hold a brace, quote, space or parenthesis, so
none can carry a Go template into a hook argument, which Helmfile renders again when the
hook fires (helmfile.yaml.gotmpl, cnpg.expectedImage). */}}
{{- define "imageName.pattern" -}}
{{- $component := `[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*` -}}
(?:{{ $component }}(?::[0-9]{1,5})?/)?{{ $component }}(?:/{{ $component }})*
{{- end -}}

{{/* repository:tag, with an optional registry port and no digest. */}}
{{- define "taggedImage.pattern" -}}
^{{ include "imageName.pattern" . }}:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$
{{- end -}}

{{/* repository@sha256:<64 hex characters>, optionally with a tag before the digest. */}}
{{- define "digestImage.pattern" -}}
^{{ include "imageName.pattern" . }}(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[a-fA-F0-9]{64}$
{{- end -}}

{{/* Fails unless .ref is repository:tag or repository@sha256:<64 hex characters>. validate
(helmfile/_validate.tpl) runs it at build for every image the state supplies, and imageRef
for each reference it splits. Args: ref, name (the state key or lock entry messages name). */}}
{{- define "image.check" -}}
{{- if not (regexMatch (include "taggedImage.pattern" .) .ref) -}}
{{- if not (contains "@" .ref) -}}
{{- fail (printf "%s must be repository:tag or repository@sha256:<64 hex characters>" .name) -}}
{{- else if not (regexMatch (include "digestImage.pattern" .) .ref) -}}
{{- fail (printf "%s digest references must be repository@sha256:<64 hex characters>" .name) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* The upstream charts accept repository/tag fields, not digest references.
Keep registry ports in the repository by splitting only the final tag separator. */}}
{{- define "taggedImage" -}}
{{- if not (regexMatch (include "taggedImage.pattern" .) .) -}}
{{- fail "upstream image must be repository:tag (registry ports are supported; digest references are not)" -}}
{{- end -}}
repository: {{ regexReplaceAll ":[^:]*$" . "" | quote }}
tag: {{ regexFind "[^:]+$" . | quote }}
{{- end -}}

{{/* repository:tag or repository@sha256:<digest> as repository, tag and digest, one of tag and
digest empty, for the charts that take either (the bootstrap chart, the collector chart).
Args: ref, name (what the messages name: a state key or a lock entry). */}}
{{- define "imageRef" -}}
{{- include "image.check" . -}}
{{- if contains "@" .ref -}}
repository: {{ regexReplaceAll "@.*$" .ref "" | quote }}
tag: ""
digest: {{ regexReplaceAll "^[^@]*@" .ref "" | quote }}
{{- else -}}
{{- include "taggedImage" .ref }}
digest: ""
{{- end -}}
{{- end -}}

{{/* The reference for lock entry .key (temporalServer, temporalAdminTools, temporalUi, collector):
upstreamImages.<key> from state when set, else locks/upstream.lock.json. Args: values (the
state), key. The state schema has checked the kinds and keys of upstreamImages, and
upstream.validate (_passthrough.tpl) each override's form. */}}
{{- define "upstreamImage" -}}
{{- $override := "" -}}
{{- $images := index .values "upstreamImages" -}}
{{- if kindIs "map" $images }}{{ $override = index $images .key | default "" }}{{ end -}}
{{- if $override -}}
{{- $override -}}
{{- else -}}
{{- index (readFile "../locks/upstream.lock.json" | fromYaml).images .key -}}
{{- end -}}
{{- end -}}

{{/* What a message about lock entry .key names: the state key when it is set, else the lock entry. */}}
{{- define "upstreamImage.name" -}}
{{- $images := index .values "upstreamImages" -}}
{{- if and (kindIs "map" $images) (index $images .key) -}}
upstreamImages.{{ .key }}
{{- else -}}
locks/upstream.lock.json images.{{ .key }}
{{- end -}}
{{- end -}}
