# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Provide reusable JSON value overrides for proxy authentication chart tests.

Authentication and network suites share these mode fixtures so each includes a
NetworkPolicy peer and clears the Dex settings inherited from the base values.
"""

from nrotest.chart import merge_json

# A proxy auth mode with its NetworkPolicy peer and the Dex keys BASE sets cleared.
PROXY_COMMON = '{"networkPolicy":{"enabled":true,"ingressPeers":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"edge"}}}]},"auth":{"dex":{"backendUrl":"","existingSecret":""}}}'
NVPROXY = merge_json(PROXY_COMMON, '{"auth":{"mode":"nvproxy"}}')
TELEPORT = merge_json(
    PROXY_COMMON,
    '{"auth":{"mode":"teleport","teleport":{"appName":"remediation-orchestrator","issuer":"teleport.example.org"}}}',
)
OIDC_PROXY = merge_json(PROXY_COMMON, '{"auth":{"mode":"oidcProxy"}}')
