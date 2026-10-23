# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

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
