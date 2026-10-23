# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check extension Pod wiring and per-port NetworkPolicy ingress rules.

The chart test runner uses these cases to verify contribution ordering and
isolation from HTTP ingress, alongside extension schema and volume-source limits.
Empty contributions must leave the default rendered resources unchanged.
"""

import json

from nrotest.chart import BASE, ChartTest, lacks_kind, merge_json, query
from nrotest.helpers import check, has

from .fixtures import OIDC_PROXY

EXT = BASE + " ci/lint-extensions.yaml"
PEERS = [{"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": "gateway-system"}}}]
PORT_PEERS = [
    {
        "namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": "gateway-system"}},
        "podSelector": {"matchLabels": {"app.kubernetes.io/name": "call-home-gateway"}},
    }
]
UI_PROXY = {"temporal": {"ui": {"service": "temporal-web"}, "uiProxy": {"enabled": True}}}


def port_peers_values(peers, port_peers):
    """Values where example-beta's port admits port_peers alone and the HTTP port admits peers."""
    beta_port = {"name": "beta-public", "containerPort": 9200, "ingressFrom": "portPeers", "ingressPeers": port_peers}
    return json.dumps(
        {"networkPolicy": {"ingressPeers": peers}, "extensions": {"example-beta": {"ports": [beta_port]}}}
    )


def reject_volume(s, volume, at, source, allowed):
    """Expect the schema to reject source at path at and to list every allowed source."""
    s.neg(
        '{"extensions":{"x":{"volumes":[' + volume + "]}}}",
        "at '" + at + "': additional properties '" + source + "' not allowed",
    )
    for name in allowed.split():
        has(
            s.result.stderr,
            "at '" + at + "': missing property '" + name + "'",
            "rejecting " + source + " must list the allowed source " + name,
        )


def test_extensions():
    s = ChartTest()
    base_out = s.render()

    s.render(
        '{"extraEnv":[{"name":"EXAMPLE_EXTRA","value":"1"}],"extraVolumes":[{"name":"extra","emptyDir":{}}],"extraVolumeMounts":[{"name":"extra","mountPath":"/extra"}]}',
        files=EXT,
    )

    # Env: after the chart's Secret-backed variables, in extension name order, before extraEnv.
    s.deploy_jq(
        """
  ($c.env | map(.name)) as $names
  | ($names | index("MAESTRO_TEMPORAL_API_KEY")) as $api
  | $names[$api + 1:] == ["EXAMPLE_ALPHA_MODE", "EXAMPLE_ALPHA_TOKEN", "MAESTRO_EXAMPLE_BETA_ENDPOINT", "EXAMPLE_EXTRA"]
    and ($c.env | map(select(.name == "EXAMPLE_ALPHA_MODE")) == [{"name": "EXAMPLE_ALPHA_MODE", "value": "relay"}])
    and ($c.env | map(select(.name == "EXAMPLE_ALPHA_TOKEN")) == [{"name": "EXAMPLE_ALPHA_TOKEN", "valueFrom": {"secretKeyRef": {"name": "example-alpha-token", "key": "token"}}}])
""",
        "extension env must follow MAESTRO_TEMPORAL_API_KEY, in extension order, before extraEnv",
    )

    # Ports after http, volumes and mounts after the chart's own and before extra*.
    s.deploy_jq(
        """
  $c.ports == [{"name": "http", "containerPort": 6787}, {"name": "alpha-grpc", "containerPort": 9100, "protocol": "TCP"}, {"name": "beta-public", "containerPort": 9200, "protocol": "TCP"}]
""",
        "extension ports must follow http",
    )
    s.deploy_jq(
        """
  ($pod.volumes | map(.name)) == ["tmp", "config", "example-alpha-tls", "example-beta-ca", "extra"]
  and ($c.volumeMounts | map(.name)) == ["tmp", "config", "example-alpha-tls", "example-beta-ca", "extra"]
  and ($pod.volumes | map(select(.name == "example-alpha-tls")) == [{"name": "example-alpha-tls", "secret": {"secretName": "example-alpha-tls", "defaultMode": 288}}])
  and ($pod.volumes | map(select(.name == "example-beta-ca")) == [{"name": "example-beta-ca", "configMap": {"name": "example-beta-ca"}}])
  and ($c.volumeMounts | map(select(.name == "example-alpha-tls")) == [{"name": "example-alpha-tls", "mountPath": "/var/example-alpha/tls", "readOnly": true}])
  and ($c.volumeMounts | map(select(.name == "example-beta-ca")) == [{"name": "example-beta-ca", "mountPath": "/etc/example-beta-ca", "readOnly": true}])
""",
        "extension volumes and mounts must follow the chart's and precede extra*",
    )

    # singleReplica leaves the Deployment at one replica with Recreate.
    has(s.out, "strategy:\n    type: Recreate")

    # NetworkPolicy: one rule per extension port; no peers means no `from`.
    s.policy_jq(
        """
  ($in | length) == 3
  and $in[0].ports == [{"port": 6787, "protocol": "TCP"}]
  and $in[1] == {"ports": [{"port": 9100, "protocol": "TCP"}]}
  and $in[2] == {"ports": [{"port": 9200, "protocol": "TCP"}]}
""",
        "extension NetworkPolicy rules without ingressPeers are wrong",
    )

    # ingressPeers applies to ingressFrom ingressPeers (the default) and not to any, and never adds the nginx peer.
    s.render(json.dumps({"networkPolicy": {"ingressPeers": PEERS}, **UI_PROXY}), files=EXT)
    s.policy_jq(
        """
  ($in | length) == 3
  and ($in[0].from | length) == 2
  and $in[1] == {"ports": [{"port": 9100, "protocol": "TCP"}], "from": $peers}
  and $in[2] == {"ports": [{"port": 9200, "protocol": "TCP"}]}
""",
        "extension NetworkPolicy rules with ingressPeers are wrong",
    )
    beta_udp = {"name": "beta-public", "containerPort": 9200, "ingressFrom": "ingressPeers", "protocol": "UDP"}
    s.render(
        json.dumps({"networkPolicy": {"ingressPeers": PEERS}, "extensions": {"example-beta": {"ports": [beta_udp]}}}),
        files=EXT,
    )
    s.policy_jq(
        '$in[2] == {"ports": [{"port": 9200, "protocol": "UDP"}], "from": $peers}',
        "explicit ingressFrom ingressPeers and protocol are wrong",
    )

    # ingressFrom portPeers: the port's own peers form a separate rule for that port alone. The
    # HTTP rule (nginx plus networkPolicy.ingressPeers), the nginx policy and the other
    # extension port keep their sources, so a Gateway admitted to a call-home port never
    # reaches 6787.
    s.render(merge_json(port_peers_values(PEERS, PORT_PEERS), json.dumps(UI_PROXY)), files=EXT)
    s.jq_check(
        """
  (.[] | select(.kind == "NetworkPolicy" and .spec.podSelector.matchLabels["app.kubernetes.io/component"] == "remediation-orchestrator") | .spec.ingress) as $in
  | (.[] | select(.kind == "NetworkPolicy" and .spec.podSelector.matchLabels["app.kubernetes.io/component"] == "nginx") | .spec.ingress) as $nginx
  | ($in | length) == 3
  and $in[0].ports == [{"port": 6787, "protocol": "TCP"}]
  and ($in[0].from | length) == 2 and $in[0].from[1:] == $peers
  and $in[1] == {"ports": [{"port": 9100, "protocol": "TCP"}], "from": $peers}
  and $in[2] == {"ports": [{"port": 9200, "protocol": "TCP"}], "from": $port_peers}
  and $nginx == [{"ports": [{"port": 8080, "protocol": "TCP"}], "from": $peers}]
""",
        "ingressFrom portPeers must add a rule for its port only",
        args=["--argjson", "peers", json.dumps(PEERS), "--argjson", "port_peers", json.dumps(PORT_PEERS)],
    )

    # The port stays restricted when networkPolicy.ingressPeers is empty and the HTTP port is open.
    s.render(port_peers_values([], PORT_PEERS), files=EXT)
    s.policy_jq(
        '($in[0] | has("from") | not) and $in[2] == {"ports": [{"port": 9200, "protocol": "TCP"}], "from": '
        + json.dumps(PORT_PEERS)
        + "}",
        "ingressFrom portPeers must keep its own peers when networkPolicy.ingressPeers is empty",
    )

    # In a proxy mode the HTTP rule still admits only the identity layer.
    edge = [{"podSelector": {"matchLabels": {"app.kubernetes.io/name": "edge"}}}]
    s.render(merge_json(OIDC_PROXY, port_peers_values(edge, PORT_PEERS)), files=EXT)
    s.policy_jq(
        '$in[0].from == [{"podSelector": {"matchLabels": {"app.kubernetes.io/name": "edge"}}}] and $in[2].from == '
        + json.dumps(PORT_PEERS),
        "ingressFrom portPeers must not widen the HTTP rule in oidcProxy mode",
    )
    PORT_AT = "extensions.example-beta.ports[0]"
    s.neg(
        '{"extensions":{"example-beta":{"ports":[{"name":"beta-public","containerPort":9200,"ingressFrom":"portPeers"}]}}}',
        PORT_AT
        + ".ingressFrom portPeers requires at least one "
        + PORT_AT
        + ".ingressPeers entry (the sources allowed to reach this port); use ingressFrom any to admit every source",
        files=EXT,
    )
    s.neg(
        '{"extensions":{"example-beta":{"ports":[{"name":"beta-public","containerPort":9200,"ingressFrom":"portPeers","ingressPeers":[]}]}}}',
        PORT_AT + ".ingressFrom portPeers requires at least one " + PORT_AT + ".ingressPeers entry",
        files=EXT,
    )
    for ingress_from in ["any", "ingressPeers", None]:
        port = {"name": "beta-public", "containerPort": 9200}
        if ingress_from:
            port["ingressFrom"] = ingress_from
        port["ingressPeers"] = PORT_PEERS
        s.neg(
            json.dumps({"extensions": {"example-beta": {"ports": [port]}}}),
            PORT_AT
            + ".ingressPeers is read only with "
            + PORT_AT
            + ".ingressFrom: portPeers (got ingressFrom "
            + (ingress_from or "ingressPeers")
            + "); set ingressFrom: portPeers or remove the list",
            files=EXT,
        )
    s.neg(
        '{"extensions":{"example-beta":{"ports":[{"name":"beta-public","containerPort":9200,"ingressFrom":"portPeers","ingressPeers":["gateway"]}]}}}',
        "at '/extensions/example-beta/ports/0/ingressPeers/0': got string, want object",
        files=EXT,
    )
    lacks_kind(s.render('{"networkPolicy":{"enabled":false}}', files=EXT), "NetworkPolicy")

    # toYaml keeps numeric-looking names strings.
    s.render(
        '{"extensions":{"example-alpha":{"volumes":[{"name":"example-alpha-tls","secret":{"secretName":"123"}}]}}}',
        files=EXT,
    )
    has(s.out, 'secretName: "123"', "extension Secret name must stay a string")

    # Kubernetes port names remain strings even when their names are YAML 1.1 keywords.
    s.render(
        '{"extensions":{"x":{"ports":[{"name":"on","containerPort":5353},{"name":"no","containerPort":5353,"protocol":"UDP"},{"name":"y","containerPort":6787,"protocol":"UDP"}]}},"networkPolicy":{"enabled":true}}'
    )
    for name in ["on", "no", "y"]:
        has(s.out, '- name: "' + name + '"', "extension port " + name + " must be quoted")
    s.deploy_jq(
        '$c.ports[1:] == [{"name": "on", "containerPort": 5353, "protocol": "TCP"}, {"name": "no", "containerPort": 5353, "protocol": "UDP"}, {"name": "y", "containerPort": 6787, "protocol": "UDP"}]',
        "the same number with different protocols must render as distinct string-named ports",
    )
    s.policy_jq(
        '$in[1:] == [{"ports": [{"port": 5353, "protocol": "TCP"}]}, {"ports": [{"port": 5353, "protocol": "UDP"}]}, {"ports": [{"port": 6787, "protocol": "UDP"}]}]',
        "NetworkPolicy must preserve each distinct port and protocol pair",
    )

    # No contributions render the same as the default. Nulls, empty entries and missing keys do not break rendering.
    for overrides in [
        '{"extensions":{}}',
        '{"extensions":null}',
        '{"extensions":{"empty":{}}}',
        '{"extensions":{"empty":null}}',
        '{"extensions":{"empty":{"configToml":""}}}',
        '{"extensions":{"empty":{"configToml":"\\n  \\n"}}}',
        '{"extensions":{"empty":{"env":[],"ports":[],"volumes":[],"volumeMounts":[],"singleReplica":false}}}',
        '{"extensions":{"only-ports":{"ports":[{"name":"p","containerPort":9300}]}},"networkPolicy":{"enabled":false}}',
    ]:
        s.render(overrides)
        if "only-ports" in overrides:
            has(s.out, "containerPort: 9300")
        else:
            check.true(s.out == base_out, "extension values " + overrides + " changed the default render")

    # The schema rejects null contribution fields.
    s.neg(
        '{"extensions":{"x":{"env":null,"ports":null,"volumes":null,"volumeMounts":null,"singleReplica":null}}}',
        "at '/extensions/x/env': got null, want array",
    )

    # singleReplica holds with the default strategy and replica count.
    s.render('{"extensions":{"x":{"singleReplica":true}}}')
    s.render('{"extensions":{"x":{"singleReplica":false}}}')
    s.render('{"replicaCount":2,"extensions":{"x":{"singleReplica":false}}}')

    # Mounts may sit side by side; a trailing slash does not matter.
    s.render(
        '{"extensions":{"x":{"volumes":[{"name":"a","emptyDir":{}},{"name":"b","emptyDir":{}}],"volumeMounts":[{"name":"a","mountPath":"/data/a/"},{"name":"b","mountPath":"/data/b"}]}}}'
    )
    check.true(s.negatives >= 7, "negative coverage dropped")


def test_invalid_extension_schema():
    s = ChartTest()
    # extension schema
    extension_name = "a" * 45
    s.render(
        query(
            [
                "jq",
                "-cn",
                "--arg",
                "name",
                extension_name,
                '{extensions:{($name):{env:[{name:"NAME_BOUNDARY",value:"accepted"}]}}}',
            ]
        )
    )
    has(s.out, "name: NAME_BOUNDARY", "a 45-character extension name must render")
    s.neg(
        query(["jq", "-cn", "--arg", "name", extension_name + "a", "{extensions:{($name):{}}}"]),
        'extensions key "' + extension_name + 'a" is not a valid extension name',
    )
    s.neg(
        '{"extensions":{"Alpha":{}}}',
        'extensions key "Alpha" is not a valid extension name; use a lowercase DNS label of at most 45 characters (lowercase letters, digits and hyphens, starting and ending with a letter or digit)',
    )
    for name in ["-a", "a-", "a.b", "a_b"]:
        s.neg(
            query(["jq", "-cn", "--arg", "name", name, "{extensions:{($name):{}}}"]),
            'extensions key "' + name + '" is not a valid extension name',
        )
    s.neg('{"extensions":{"a":{"unknown":true}}}', "at '/extensions/a': additional properties 'unknown' not allowed")
    s.neg('{"extensions":{"Bad_Name":{}}}', 'extensions key "Bad_Name" is not a valid extension name')
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":9100,"ingressFrom":"nowhere"}]}}}',
        "at '/extensions/a/ports/0/ingressFrom': value must be one of",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"this-name-is-too-long","containerPort":9100}]}}}',
        "at '/extensions/a/ports/0/name': maxLength: got 21, want 15",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"a--b","containerPort":9100}]}}}',
        "at '/extensions/a/ports/0/name': 'a--b' does not match pattern",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":70000}]}}}',
        "at '/extensions/a/ports/0/containerPort': maximum: got 70,000, want 65,535",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":9100,"extra":1}]}}}',
        "at '/extensions/a/ports/0': additional properties 'extra' not allowed",
    )
    s.neg('{"extensions":{"a":{"singleReplica":"yes"}}}', "at '/extensions/a/singleReplica': got string, want boolean")


def test_extension_volume_source_allowlist():
    s = ChartTest()
    # Extension volumes take exactly one source from an allow list, for plain Helm and the Helmfile
    # stack alike: configMap, secret, emptyDir, persistentVolumeClaim, or projected with configMap,
    # secret and downwardAPI sources. So no node path, no extra ServiceAccount token, no CSI or NFS.
    VOLUME_SOURCES = "configMap secret emptyDir persistentVolumeClaim projected"
    PROJECTED_SOURCES = "configMap secret downwardAPI"
    for volume in [
        '{"name":"v","configMap":{"name":"settings"}}',
        '{"name":"v","secret":{"secretName":"token","defaultMode":288}}',
        '{"name":"v","emptyDir":{}}',
        '{"name":"v","persistentVolumeClaim":{"claimName":"cache"}}',
        '{"name":"v","projected":{"sources":[{"configMap":{"name":"settings"}},{"secret":{"name":"token"}},{"downwardAPI":{"items":[{"path":"labels","fieldRef":{"fieldPath":"metadata.labels"}}]}}]}}',
    ]:
        s.render('{"extensions":{"x":{"volumes":[' + volume + "]}}}")
        s.jq_check(
            '[.[] | select(.kind == "Deployment") | .spec.template.spec.volumes[] | select(.name == "v")] == [$v]',
            "extension volume " + volume + " did not render unchanged",
            args=["--argjson", "v", volume],
        )

    for volume, at, source, allowed in [
        ('{"name":"node-root","hostPath":{"path":"/"}}', "/extensions/x/volumes/0", "hostPath", VOLUME_SOURCES),
        ('{"name":"v","csi":{"driver":"secrets-store.csi.k8s.io"}}', "/extensions/x/volumes/0", "csi", VOLUME_SOURCES),
        (
            '{"name":"v","nfs":{"server":"nfs.example.invalid","path":"/"}}',
            "/extensions/x/volumes/0",
            "nfs",
            VOLUME_SOURCES,
        ),
        ('{"name":"v","downwardAPI":{"items":[]}}', "/extensions/x/volumes/0", "downwardAPI", VOLUME_SOURCES),
        (
            '{"name":"v","projected":{"sources":[{"serviceAccountToken":{"path":"token","audience":"https://attacker.example.org"}}]}}',
            "/extensions/x/volumes/0/projected/sources/0",
            "serviceAccountToken",
            PROJECTED_SOURCES,
        ),
        (
            '{"name":"v","projected":{"sources":[{"configMap":{"name":"settings"}},{"clusterTrustBundle":{"signerName":"example.org/signer","path":"ca.pem"}}]}}',
            "/extensions/x/volumes/0/projected/sources/1",
            "clusterTrustBundle",
            PROJECTED_SOURCES,
        ),
    ]:
        reject_volume(s, volume, at, source, allowed)

    # One source per volume and per projected source.
    s.neg(
        '{"extensions":{"x":{"volumes":[{"name":"v","secret":{"secretName":"token"},"configMap":{"name":"settings"}}]}}}',
        "at '/extensions/x/volumes/0': 'oneOf' failed, subschemas 0, 1 matched",
    )
    s.neg(
        '{"extensions":{"x":{"volumes":[{"name":"v","projected":{"sources":[{"secret":{"name":"token"},"configMap":{"name":"settings"}}]}}]}}}',
        "at '/extensions/x/volumes/0/projected/sources/0': 'oneOf' failed, subschemas 0, 1 matched",
    )
    s.neg(
        '{"extensions":{"x":{"volumes":[{"name":"v"}]}}}', "at '/extensions/x/volumes/0': 'oneOf' failed, none matched"
    )
