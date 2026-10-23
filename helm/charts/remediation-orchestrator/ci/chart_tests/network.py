# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check chart exposure routing and network-related value constraints.

The chart suite covers HTTPRoute backends and proxy NetworkPolicy peer restrictions,
plus invalid exposure settings and Temporal credential or policy-port combinations.
Public URL checks distinguish valid service addresses from allowed exposure hostnames.
"""

import json

from nrotest.chart import (
    LOCAL,
    PROD,
    ROUTE,
    ROUTE_API,
    SECURE,
    ChartTest,
    has_env,
    has_kind,
    lacks_kind,
    merge_json,
    query,
)
from nrotest.helpers import has, lacks

from .fixtures import NVPROXY, OIDC_PROXY, TELEPORT


def with_peers(values, *peers):
    """values with networkPolicy.ingressPeers replaced by peers."""
    return merge_json(values, json.dumps({"networkPolicy": {"ingressPeers": list(peers)}}))


def test_httproute():
    s = ChartTest()
    route = s.render(files=ROUTE)
    has_kind(route, "HTTPRoute")
    lacks_kind(route, "Ingress")
    has(route, '- "remediation-orchestrator.example.com"')
    has(route, "name: public-gateway")
    has(route, '- name: "custom-remediation-orchestrator"\n          port: 6787')
    has(route, "type: PathPrefix")
    s.render('{"temporal":{"ui":{"service":"temporal-web"},"uiProxy":{"enabled":true}}}', files=ROUTE)
    has(s.out, '- name: "custom-remediation-orchestrator-nginx"\n          port: 80')
    s.render(files=ROUTE, api=ROUTE_API)
    s.render('{"httpRoute":{"hostnames":["a.example.com","b.example.com"]}}', files=ROUTE)
    lacks(s.out, '- "remediation-orchestrator.example.com"')
    has(s.out, "- a.example.com")


def test_invalid_proxy_network_peers():
    s = ChartTest()
    # Every peer must select the proxy or agent pods. The chart rejects peers that are open by
    # construction: no selector, a selector without labels or expressions, an empty
    # namespaceSelector beside any podSelector, a malformed or out-of-range CIDR and a CIDR wider
    # than /8 (IPv4) or /32 (IPv6). dex trusts no proxy, so its peers stay unconstrained.
    PEER_FIX = "set matchLabels or matchExpressions on podSelector or namespaceSelector, or use an ipBlock of at least /8 for IPv4 or /32 for IPv6"
    for mode, values in [("nvproxy", NVPROXY), ("teleport", TELEPORT), ("oidcProxy", OIDC_PROXY)]:
        s.neg(
            with_peers(values, {"podSelector": {}}),
            "networkPolicy.ingressPeers[0] admits every source (an empty podSelector)",
        )
        s.neg(
            with_peers(values, {"namespaceSelector": {"matchLabels": {}}}),
            "networkPolicy.ingressPeers[0] admits every source (an empty namespaceSelector)",
        )
        s.neg(
            with_peers(values, {"podSelector": {"matchLabels": {"app": "edge"}}}, {"ipBlock": {"cidr": "0.0.0.0/0"}}),
            "networkPolicy.ingressPeers[1] admits every source (ipBlock 0.0.0.0/0)",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "::/0", "except": ["fd00::/8"]}}),
            "networkPolicy.ingressPeers[0] admits every source (ipBlock ::/0)",
        )
        s.neg(with_peers(values, {}), "networkPolicy.ingressPeers[0] admits every source (no selector)")
        s.neg(
            with_peers(values, {"podSelector": {"matchLabels": {}}, "namespaceSelector": {"matchExpressions": []}}),
            "networkPolicy.ingressPeers[0] admits every source (an empty namespaceSelector)",
        )

        # An empty namespaceSelector beside a labelled podSelector selects that label in every namespace.
        for peer in [
            {"namespaceSelector": {}, "podSelector": {"matchExpressions": [{"key": "app", "operator": "Exists"}]}},
            {"namespaceSelector": {"matchLabels": {}}, "podSelector": {"matchLabels": {"app": "edge"}}},
        ]:
            s.neg(
                with_peers(values, peer),
                "networkPolicy.ingressPeers[0] selects pods in every namespace (an empty namespaceSelector); auth.mode="
                + mode
                + " requires each peer to select only the pods of",
            )

        # The two halves of the address space, ranges just wider than the floor and a leading-zero /0.
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "0.0.0.0/1"}}, {"ipBlock": {"cidr": "128.0.0.0/1"}}),
            "networkPolicy.ingressPeers[0] admits too wide a range (ipBlock 0.0.0.0/1); auth.mode="
            + mode
            + " requires each peer to select only the pods of",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "::/1"}}),
            "networkPolicy.ingressPeers[0] admits too wide a range (ipBlock ::/1)",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "10.0.0.0/7"}}),
            "networkPolicy.ingressPeers[0] admits too wide a range (ipBlock 10.0.0.0/7)",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "2001:db8::/31"}}),
            "networkPolicy.ingressPeers[0] admits too wide a range (ipBlock 2001:db8::/31)",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "0.0.0.0/00"}}),
            "networkPolicy.ingressPeers[0] admits every source (ipBlock 0.0.0.0/00)",
        )

        # A CIDR the chart cannot read is rejected before the API server sees it.
        for ip_block in [
            {},
            {"cidr": "0.0.0.0/0 "},
            {"cidr": "10.0.0.0"},
            {"cidr": "10.0.0.0/x"},
            {"cidr": 8},
            "10.0.0.0/8",
        ]:
            got = json.dumps(ip_block.get("cidr") if isinstance(ip_block, dict) else "")
            s.neg(
                with_peers(values, {"ipBlock": ip_block}),
                "networkPolicy.ingressPeers[0].ipBlock.cidr must be an IP address and prefix length such as 10.0.0.0/24 or fd00::/64 (got "
                + got
                + "); auth.mode="
                + mode
                + " checks every peer's range",
            )

        # A CIDR outside the address space: a prefix past /32 or /128, or an octet past 255.
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "10.0.0.0/33"}}),
            'networkPolicy.ingressPeers[0].ipBlock.cidr prefix length must be at most /32 for IPv4 or /128 for IPv6 (got "10.0.0.0/33"); auth.mode='
            + mode
            + " checks every peer's range",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "999.1.1.1/24"}}),
            'networkPolicy.ingressPeers[0].ipBlock.cidr IPv4 octets must be 0 to 255 (got "999.1.1.1/24"); auth.mode='
            + mode
            + " checks every peer's range",
        )
        s.neg(
            with_peers(values, {"ipBlock": {"cidr": "fd00::/129"}}),
            'networkPolicy.ingressPeers[0].ipBlock.cidr prefix length must be at most /32 for IPv4 or /128 for IPv6 (got "fd00::/129")',
        )

        # Nearest allowed shapes: a labelled namespace with a labelled or empty podSelector, and
        # CIDRs at or inside the floor.
        gateway_namespace = {"matchLabels": {"kubernetes.io/metadata.name": "gateway-system"}}
        s.render(
            with_peers(
                values,
                {
                    "namespaceSelector": gateway_namespace,
                    "podSelector": {"matchLabels": {"app.kubernetes.io/name": "envoy"}},
                },
            )
        )
        s.render(with_peers(values, {"namespaceSelector": gateway_namespace}, {"ipBlock": {"cidr": "10.0.0.0/8"}}))
        s.render(
            with_peers(
                values,
                {
                    "namespaceSelector": {
                        "matchExpressions": [
                            {"key": "kubernetes.io/metadata.name", "operator": "In", "values": ["gateway-system"]}
                        ]
                    },
                    "podSelector": {},
                },
            )
        )
        cidrs = s.render(
            with_peers(
                values,
                {"ipBlock": {"cidr": "192.0.2.10/32"}},
                {"ipBlock": {"cidr": "fd00::/32", "except": ["fd00::1/128"]}},
                {"ipBlock": {"cidr": "2001:db8::10/128"}},
                {"ipBlock": {"cidr": "255.255.255.255/32"}},
            )
        )
        has(cidrs, "cidr: fd00::/32")

    s.neg(
        merge_json(NVPROXY, '{"networkPolicy":{"ingressPeers":[{"namespaceSelector":{}}]}}'),
        "auth.mode=nvproxy requires each peer to select only the pods of the proxy: " + PEER_FIX,
    )
    s.neg(
        merge_json(TELEPORT, '{"networkPolicy":{"ingressPeers":[{"namespaceSelector":{}}]}}'),
        "auth.mode=teleport requires each peer to select only the pods of the Teleport agent: " + PEER_FIX,
    )
    s.neg(
        merge_json(OIDC_PROXY, '{"networkPolicy":{"ingressPeers":[{"ipBlock":{"cidr":"0.0.0.0/1"}}]}}'),
        "auth.mode=oidcProxy requires each peer to select only the pods of the proxy: use an ipBlock prefix of at least /8 for IPv4 or /32 for IPv6, or a selector with matchLabels or matchExpressions",
    )

    # dex peers stay unconstrained, including the shapes the proxy modes reject.
    s.render('{"networkPolicy":{"enabled":true,"ingressPeers":[{"podSelector":{}}]}}')
    s.render(
        '{"networkPolicy":{"enabled":true,"ingressPeers":[{"namespaceSelector":{},"podSelector":{"matchLabels":{"app":"edge"}}},{"ipBlock":{"cidr":"0.0.0.0/1"}}]}}'
    )


def test_invalid_temporal_credentials_and_policy_ports():
    s = ChartTest()
    # Temporal credentials
    s.neg('{"temporal":{"auth":{"mode":"apiKey"}}}', "apiKey.existingSecret is required", files=LOCAL)
    s.neg('{"temporal":{"auth":{"mode":"mtls"}}}', "mtls.existingSecret is required", files=LOCAL)
    s.neg('{"temporal":{"auth":{"apiKey":{"existingSecret":"token"}}}}', "mutually exclusive", files=SECURE)
    s.neg(
        '{"temporal":{"auth":{"mode":"apiKey","apiKey":{"existingSecret":"token"}}}}',
        "mutually exclusive",
        files=SECURE,
    )
    s.neg('{"temporal":{"auth":{"mtls":{"certKey":"tls.key"}}}}', "must be distinct", files=SECURE)
    s.neg(
        '{"temporal":{"auth":{"apiKey":{"existingSecret":"token"}}}}',
        "requires temporal.auth.apiKey.existingSecret and",
        files=LOCAL,
    )
    s.neg('{"temporal":{"auth":{"mtls":{"serverName":"temporal"}}}}', "require temporal.auth.mode=mtls", files=LOCAL)

    # Temporal UI policy port must be a valid port number or container port name.
    for port in [
        "0",
        "65536",
        "1.5",
        '"8080"',
        '""',
        '"web--http"',
        '"-http"',
        '"http-"',
        '"HTTP"',
        '"abcdefghijklmnop"',
    ]:
        s.neg(
            query(
                ["jq", "-cn", "--argjson", "port", port, "{temporal: {uiProxy: {networkPolicy: {webPodPort: $port}}}}"]
            ),
            "at '/temporal/uiProxy/networkPolicy/webPodPort': 'anyOf' failed",
            files=PROD,
        )
    s.neg(
        '{"temporal":{"uiProxy":{"networkPolicy":{"webPodPort":null}}}}',
        "at '/temporal/uiProxy/networkPolicy': missing property 'webPodPort'",
        files=PROD,
    )


def test_invalid_exposure():
    s = ChartTest()
    # exposure
    s.neg('{"httpRoute":{"enabled":true,"parentRefs":[{"name":"gw"}]}}', "mutually exclusive", files=SECURE)
    s.neg('{"ingress":{"tlsSecretName":""}}', "ingress.tlsSecretName is required", files=SECURE)
    s.neg(
        '{"httpRoute":{"parentRefs":[]}}',
        "httpRoute.enabled requires at least one entry in httpRoute.parentRefs",
        files=ROUTE,
    )
    s.neg('{"temporal":{"uiProxy":{"enabled":true}}}', "temporal.uiProxy.enabled=true requires temporal.ui.service")
    s.neg('{"temporal":{"ui":{"service":"web"},"uiProxy":{"enabled":true,"image":{"tag":""}}}}', "uiProxy.image")


def test_invalid_public_url_and_exposure_hosts():
    s = ChartTest()
    # publicUrl: no empty port, and Ingress or HTTPRoute hosts must be DNS names. An IP publicUrl
    # still works without exposure.
    for url in ["https://nro.example.org:", "https://nro.example.org:/", "https://[2001:db8::1]:"]:
        s.guard(
            json.dumps({"publicUrl": url}),
            'publicUrl ends with a colon but no port (got "'
            + url
            + '"); remove the colon or add a port, for example https://nro.example.org:8443',
        )
    for url in [
        "https://nro.example.org:https",
        "https://nro.example.org:443:443",
        "https://nro.example.org:123456",
        "https://[2001:db8::1",
    ]:
        s.neg(json.dumps({"publicUrl": url}), "publicUrl must be scheme://host[:port]")
    s.guard(
        '{"publicUrl":"https://192.0.2.10"}',
        "publicUrl host 192.0.2.10 is an IP address, but ingress.enabled=true uses it as the Ingress host, which must be a DNS name; set publicUrl to a DNS name such as https://nro.example.org",
        files=SECURE,
    )
    s.guard(
        '{"publicUrl":"https://[2001:db8::1]:8443"}',
        "publicUrl host 2001:db8::1 is an IP address, but ingress.enabled=true uses it as the Ingress host, which must be a DNS name; set publicUrl to a DNS name such as https://nro.example.org",
        files=SECURE,
    )
    for url, url_host in [("https://[2001:db8::1]:8443", "2001:db8::1"), ("https://192.0.2.10", "192.0.2.10")]:
        s.guard(
            json.dumps({"publicUrl": url}),
            "publicUrl host "
            + url_host
            + " is an IP address, but httpRoute.enabled=true with empty httpRoute.hostnames uses it as the HTTPRoute hostname, which must be a DNS name; set publicUrl to a DNS name or list DNS names in httpRoute.hostnames",
            files=ROUTE,
        )
    s.render('{"publicUrl":"https://[2001:db8::1]:8443","httpRoute":{"hostnames":["nro.example.org"]}}', files=ROUTE)
    has(s.out, "- nro.example.org")
    has_env(s.out, "MAESTRO_HOST", "[2001:db8::1]:8443")
    s.render('{"publicUrl":"https://192.0.2.10:8443"}')
    has_env(s.out, "MAESTRO_HOST", "192.0.2.10:8443")
    s.render('{"publicUrl":"https://[2001:db8::1]"}')
    has_env(s.out, "MAESTRO_HOST", "[2001:db8::1]")
