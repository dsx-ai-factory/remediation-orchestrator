# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check that extension contributions cannot collide with chart or operator wiring.

The chart test runner uses these cases to reject duplicate environment and port
assignments, volume ownership violations, and overlapping normalized mount paths.
They also enforce the replica and deployment strategy required by singleReplica.
"""

import json

from nrotest.chart import ChartTest, merge_json

from .fixtures import TELEPORT

VOL = {"name": "vol", "emptyDir": {}}
MOUNT = {"name": "vol", "mountPath": "/data"}
EXT_RESERVED_ERROR = (
    "an extension cannot replace the service account token or the system trust store; choose another path"
)


def with_extensions(extensions, **values):
    return json.dumps({"extensions": extensions, **values})


def mounted_at(path, **mount):
    """Extensions where extension "a" mounts its one emptyDir volume at path."""
    return {"a": {"volumes": [VOL], "volumeMounts": [{"name": "vol", "mountPath": path, **mount}]}}


def test_extension_contribution_collisions():
    s = ChartTest()
    s.neg(
        '{"extensions":{"a":{"env":[{"name":"SHARED","value":"1"}]},"b":{"env":[{"name":"SHARED","value":"2"}]}}}',
        "extensions.b.env[0] sets SHARED, which extensions.a.env already sets",
    )
    s.neg(
        '{"extensions":{"a":{"env":[{"name":"X","value":"1"},{"name":"X","value":"2"}]}}}',
        "extensions.a.env[1] sets X, which extensions.a.env already sets",
    )
    s.neg(
        '{"extensions":{"a":{"env":[{"name":"MAESTRO_HOST","value":"x"}]}}}',
        "extensions.a.env[0] sets MAESTRO_HOST, which the chart already sets",
    )
    for name in [
        "MAESTRO_DB_CONNECTION_STRING",
        "MAESTRO_DEX_CLIENT_SECRET",
        "MAESTRO_TEMPORAL_API_KEY",
        "MAESTRO_TELEPORT_ISSUER",
        "MAESTRO_TELEPORT_AUDIENCE",
        "MAESTRO_TELEPORT_JWKS_URL",
    ]:
        s.neg(
            with_extensions({"a": {"env": [{"name": name, "value": "x"}]}}),
            "extensions.a.env[0] sets " + name + ", which the chart already sets",
        )

    # Teleport settings stay chart-owned in teleport mode too, where the chart renders them.
    s.neg(
        merge_json(TELEPORT, '{"extensions":{"a":{"env":[{"name":"MAESTRO_TELEPORT_ISSUER","value":"x"}]}}}'),
        "extensions.a.env[0] sets MAESTRO_TELEPORT_ISSUER, which the chart already sets",
    )
    s.neg(
        merge_json(TELEPORT, '{"extraEnv":[{"name":"MAESTRO_TELEPORT_ISSUER","value":"x"}]}'),
        "extraEnv cannot set MAESTRO_TELEPORT_ISSUER: the MAESTRO_ prefix is reserved for chart-managed variables",
    )
    s.neg(
        '{"extensions":{"a":{"env":[{"name":"SHARED","value":"1"}]}},"extraEnv":[{"name":"SHARED","value":"2"}]}',
        "extraEnv name SHARED is already set by extensions.a.env",
    )
    s.neg(
        '{"extensions":{"a":{"env":[{"valueFrom":{"fieldRef":{"fieldPath":"metadata.name"}}}]}}}',
        "at '/extensions/a/env/0': missing property 'name'",
    )
    s.neg(
        '{"extraEnv":[{"name":"MAESTRO_X","value":"1"}],"extensions":{"a":{"env":[{"name":"MAESTRO_Y","value":"1"}]}}}',
        "extraEnv cannot set MAESTRO_X",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"http","containerPort":9100}]}}}',
        "extensions.a.ports[0].name http is already used by the chart",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":9100}]},"b":{"ports":[{"name":"p","containerPort":9101}]}}}',
        "extensions.b.ports[0].name p is already used by extensions.a.ports",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":6787}]}}}',
        "extensions.a.ports[0].containerPort 6787/TCP is already used by the chart; choose a unique port and protocol pair",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":9100}]},"b":{"ports":[{"name":"q","containerPort":9100,"protocol":"TCP"}]}}}',
        "extensions.b.ports[0].containerPort 9100/TCP is already used by extensions.a.ports; choose a unique port and protocol pair",
    )
    s.neg(
        '{"extensions":{"a":{"ports":[{"name":"p","containerPort":5353,"protocol":"UDP"},{"name":"q","containerPort":5353,"protocol":"UDP"}]}}}',
        "extensions.a.ports[1].containerPort 5353/UDP is already used by extensions.a.ports; choose a unique port and protocol pair",
    )
    s.neg(
        '{"extensions":{"a":{"volumes":[{"name":"tmp","emptyDir":{}}]}}}',
        "extensions.a.volumes[0].name tmp is already used by the chart",
    )
    s.neg(
        '{"extensions":{"a":{"volumes":[{"name":"temporal-tls","emptyDir":{}}]}}}',
        "extensions.a.volumes[0].name temporal-tls is already used by the chart",
    )
    s.neg(
        with_extensions({"a": {"volumes": [VOL]}, "b": {"volumes": [VOL]}}),
        "extensions.b.volumes[0].name vol is already used by extensions.a.volumes",
    )
    s.neg(
        with_extensions({"a": {"volumes": [VOL]}}, extraVolumes=[VOL]),
        "extraVolumes name vol is already used by extensions.a.volumes",
    )
    s.neg(
        with_extensions({"a": {"volumes": [VOL]}, "b": {"volumeMounts": [MOUNT]}}),
        "extensions.b.volumeMounts[0] references volume vol, which is not listed in extensions.b.volumes",
    )
    s.neg(
        '{"extensions":{"a":{"volumeMounts":[{"name":"nope","mountPath":"/data"}]}}}',
        "which is not listed in extensions.a.volumes",
    )
    s.neg(
        with_extensions(
            {"a": {"volumes": [VOL]}, "b": {"volumes": [{"name": "other", "emptyDir": {}}], "volumeMounts": [MOUNT]}}
        ),
        "extensions.b.volumeMounts[0] references volume vol",
    )
    for path in [
        "/etc/remediation-orchestrator/extra",
        "/tmp",
        "/var/static",
        "/bin",
        "/var/remediation-orchestrator/temporal-tls",
        "//tmp",
        "/var//static",
        "/data/../tmp",
        "/",
        "/data/..",
    ]:
        s.neg(with_extensions(mounted_at(path)), "extensions.a.volumeMounts[0].mountPath")
        s.neg(
            json.dumps({"extraVolumes": [VOL], "extraVolumeMounts": [{"name": "vol", "mountPath": path}]}),
            "extraVolumeMounts mountPath",
        )

    # An extension cannot cover the service account token or the system trust store, nested or not.
    s.neg(
        with_extensions(mounted_at("/var/run/secrets/kubernetes.io/serviceaccount")),
        "extensions.a.volumeMounts[0].mountPath /var/run/secrets/kubernetes.io/serviceaccount overlaps reserved path /var/run/secrets/kubernetes.io/serviceaccount: "
        + EXT_RESERVED_ERROR,
    )
    s.neg(
        with_extensions(mounted_at("/etc/ssl/certs")),
        "extensions.a.volumeMounts[0].mountPath /etc/ssl/certs overlaps reserved path /etc/ssl/certs: "
        + EXT_RESERVED_ERROR,
    )
    s.neg(
        with_extensions(mounted_at("/etc/ssl")),
        "extensions.a.volumeMounts[0].mountPath /etc/ssl overlaps reserved path /etc/ssl/certs: " + EXT_RESERVED_ERROR,
    )
    s.neg(
        with_extensions(mounted_at("/etc/ssl/certs/extra-ca.pem", subPath="ca.pem")),
        "extensions.a.volumeMounts[0].mountPath /etc/ssl/certs/extra-ca.pem overlaps reserved path /etc/ssl/certs: "
        + EXT_RESERVED_ERROR,
    )

    # Nearest allowed: a sibling path for the extension, and the operator's own trust store mount.
    s.render(with_extensions(mounted_at("/etc/ssl/extension-a")))
    s.render(
        '{"extraVolumes":[{"name":"certs","emptyDir":{}}],"extraVolumeMounts":[{"name":"certs","mountPath":"/etc/ssl/certs"}]}'
    )
    s.neg(
        '{"extensions":{"a":{"volumes":[{"name":"v1","emptyDir":{}}],"volumeMounts":[{"name":"v1","mountPath":"/data"}]},"b":{"volumes":[{"name":"v2","emptyDir":{}}],"volumeMounts":[{"name":"v2","mountPath":"/data/sub"}]}}}',
        "extensions.b.volumeMounts[0].mountPath /data/sub overlaps extensions.a.volumeMounts mountPath /data",
    )
    s.neg(
        '{"extensions":{"a":{"volumes":[{"name":"v1","emptyDir":{}},{"name":"v2","emptyDir":{}}],"volumeMounts":[{"name":"v1","mountPath":"/data/sub"},{"name":"v2","mountPath":"/data"}]}}}',
        "extensions.a.volumeMounts[1].mountPath /data overlaps extensions.a.volumeMounts mountPath /data/sub",
    )
    s.neg(
        '{"extensions":{"a":{"volumes":[{"name":"v1","emptyDir":{}},{"name":"v2","emptyDir":{}}],"volumeMounts":[{"name":"v1","mountPath":"/data"},{"name":"v2","mountPath":"/data/"}]}}}',
        "extensions.a.volumeMounts[1].mountPath /data overlaps",
    )
    s.neg(
        '{"extensions":{"a":{"volumes":[{"name":"v1","emptyDir":{}},{"name":"v2","emptyDir":{}}],"volumeMounts":[{"name":"v1","mountPath":"/data//sub/.."},{"name":"v2","mountPath":"/data/./sub"}]}}}',
        "extensions.a.volumeMounts[1].mountPath /data/sub overlaps extensions.a.volumeMounts mountPath /data",
    )
    s.neg(
        '{"extraVolumes":[{"name":"v1","emptyDir":{}},{"name":"v2","emptyDir":{}}],"extraVolumeMounts":[{"name":"v1","mountPath":"/data//sub/.."},{"name":"v2","mountPath":"/data/./"}]}',
        "extraVolumeMounts contains duplicate mountPath /data",
    )
    for extra_path in ["/data/more", "//data/./more"]:
        s.neg(
            with_extensions(
                mounted_at("/data"),
                extraVolumes=[{"name": "extra", "emptyDir": {}}],
                extraVolumeMounts=[{"name": "extra", "mountPath": extra_path}],
            ),
            "extraVolumeMounts mountPath /data/more overlaps extensions.a.volumeMounts mountPath /data",
        )
    s.neg(
        '{"extensions":{"a":{"singleReplica":true}},"replicaCount":2}',
        "extensions.a.singleReplica requires replicaCount: 1 and deploymentStrategy.type: Recreate",
    )
    s.neg(
        '{"extensions":{"a":{"singleReplica":true}},"deploymentStrategy":{"type":"RollingUpdate"}}',
        "extensions.a.singleReplica requires replicaCount: 1 and deploymentStrategy.type: Recreate",
    )
    s.neg(
        '{"extensions":{"a":{"singleReplica":true}},"deploymentStrategy":null}',
        "at '': missing property 'deploymentStrategy'",
    )
    s.neg(
        '{"extensions":{"a":{"singleReplica":true}},"deploymentStrategy":{"type":null}}',
        "at '/deploymentStrategy': missing property 'type'",
    )
    s.neg(
        '{"extensions":{"a":{"singleReplica":true}},"replicaCount":null}',
        "at '': missing property 'replicaCount'",
    )
