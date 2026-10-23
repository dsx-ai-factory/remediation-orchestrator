# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Define shared literal payloads and Helmfile selectors for regression tests.

The case catalogs and validation runners reuse these constants so expected
diagnostics, image references and command selections stay consistent.
"""

MIGRATION_ERROR = "remediation-orchestrator.database.migrateOnStartup is not supported by the Helmfile stack"
EXTERNAL_TEMPORAL_ADDRESS = "temporal-frontend.shared.svc:7233"
DIGEST = "sha256:" + "c" * 64
# Hostile image strings, escaped for embedding inside a JSON string literal.
# The Go template actions must be rejected as text, never evaluated.
EXEC_IMAGE_PAYLOAD = 'IMG{{ exec \\"/bin/sh\\" (list \\"-c\\" \\"id\\") }}'
ENV_IMAGE_PAYLOAD = 'IMG{{\\"HOME\\"|env}}:tag'
# JSON member fragments (no enclosing braces) spliced into larger payloads.
EMPTY_DEX_SETTINGS = '"dex":{"backendUrl":"","existingSecret":"","grpcAddress":""}'
DISABLED_EXPOSURE = '"ingress":{"enabled":false},"httpRoute":{"enabled":false}'
PROXY_TRUST_VALUES = '"remediation-orchestrator":{"networkPolicy":{"enabled":true,"ingressPeers":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"edge"}}}]},"ingress":{"enabled":false},"httpRoute":{"enabled":false}}'
MIRROR = "registry.example.org:5000/mirror"
IMAGES_QUERY = '[.[] | select(.kind == "Deployment" or .kind == "Job" or .kind == "StatefulSet") | .metadata.name as $pod | .spec.template.spec | (.initContainers // []) + .containers | .[] | {pod: $pod, name, image}]'
RENDER = ["template", "--skip-deps", "--skip-refresh"]
NRO_TEMPLATE = ["-l", "name=remediation-orchestrator", *RENDER]
POSTGRES_IMAGE_OVERRIDE_VALUES = '{"postgresql":{"values":{"cluster":{"imageName":"other/postgresql:17"}}}}'
EXTERNAL_POSTGRES_VALUES = (
    '{"database":{"mode":"external","existingSecret":"shared-db-app"},"temporal":{"mode":"external","address":"'
    + EXTERNAL_TEMPORAL_ADDRESS
    + '"},"postgresql":{"values":{"backups":{"enabled":true}}}}'
)
TEMPORAL_SERVER_DIGEST_VALUES = '{"upstreamImages":{"temporalServer":"temporalio/server@' + DIGEST + '"}}'
