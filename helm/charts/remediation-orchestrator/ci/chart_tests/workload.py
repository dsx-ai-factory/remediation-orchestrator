# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check rendered workload settings and the guards that keep them valid.

The chart CI runner imports these tests for pod configuration and disruption
budgets, including a schema-driven sweep of null overrides to chart defaults.
"""

import json

from nrotest.chart import BASE, LOCAL, PROD, ROUTE, SECURE, SM_API, ChartTest, has_kind, lacks_kind, query
from nrotest.helpers import check, has


def null_override_json(case):
    """Values that set case's key, at its path, to null."""
    result = {}
    node = result
    for part in case["path"]:
        node[part] = {}
        node = node[part]
    node[case["key"]] = None
    return json.dumps(result)


def test_poddisruptionbudget_modes():
    s = ChartTest()
    s.render()
    lacks_kind(s.out, "PodDisruptionBudget")
    s.render('{"replicaCount":2}')
    has_kind(s.out, "PodDisruptionBudget")
    s.render('{"replicaCount":3,"podDisruptionBudget":{"enabled":false}}')
    lacks_kind(s.out, "PodDisruptionBudget")
    s.render('{"replicaCount":2,"podDisruptionBudget":{"enabled":true,"minAvailable":null,"maxUnavailable":"50%"}}')
    has(s.out, 'maxUnavailable: "50%"')


def test_pod_probe_and_proxy_knobs():
    s = ChartTest()

    # Defaults: the probe settings merge into each probe, and the pod runs as the image's user 10001.
    s.render()
    s.deploy_jq(
        """$c.startupProbe == {"tcpSocket": {"port": "http"}, "periodSeconds": 5, "failureThreshold": 60}
  and $c.livenessProbe == {"httpGet": {"path": "/healthz", "port": "http"}, "periodSeconds": 10, "timeoutSeconds": 2, "failureThreshold": 3}
  and $c.readinessProbe == {"httpGet": {"path": "/readyz", "port": "http"}, "periodSeconds": 5, "timeoutSeconds": 2, "failureThreshold": 3}
  and $pod.securityContext.runAsUser == 10001 and $pod.securityContext.runAsGroup == 10001 and $pod.securityContext.fsGroup == 10001
  and $pod.terminationGracePeriodSeconds == 60 and ($c | has("envFrom") | not)
  and ([$pod | has("priorityClassName", "nodeSelector", "tolerations", "affinity", "topologySpreadConstraints")] | any | not)""",
        "default probes, pod security context or scheduling settings changed",
    )

    # One render sets every conventional pod knob, extraEnvFrom, the probes and the proxy's own knobs.
    # nodeSelector, tolerations and priorityClassName also reach the nginx pod; affinity and
    # topology spread do not.
    s.render(
        query(
            [
                "jq",
                "-cn",
                """{
  terminationGracePeriodSeconds: 15, priorityClassName: "nro-critical", nodeSelector: {pool: "nro"},
  tolerations: [{key: "dedicated", operator: "Equal", value: "nro", effect: "NoSchedule"}],
  affinity: {podAntiAffinity: {preferredDuringSchedulingIgnoredDuringExecution: [{weight: 1, podAffinityTerm: {topologyKey: "kubernetes.io/hostname", labelSelector: {matchLabels: {app: "nro"}}}}]}},
  topologySpreadConstraints: [{maxSkew: 1, topologyKey: "topology.kubernetes.io/zone", whenUnsatisfiable: "ScheduleAnyway", labelSelector: {matchLabels: {app: "nro"}}}],
  extraEnvFrom: [{secretRef: {name: "vault-env"}}, {configMapRef: {name: "site-env"}}],
  probes: {startup: {periodSeconds: 7, failureThreshold: 11}, liveness: {periodSeconds: 13, timeoutSeconds: 3, failureThreshold: 4},
    readiness: {periodSeconds: 6, timeoutSeconds: 4, failureThreshold: 5}},
  temporal: {uiProxy: {replicas: 3}}}""",
            ]
        ),
        files=PROD,
    )
    s.deploy_jq(
        """$pod.terminationGracePeriodSeconds == 15 and $pod.priorityClassName == "nro-critical"
  and $pod.nodeSelector == {"pool": "nro"} and ($pod.tolerations | length) == 1
  and $pod.affinity.podAntiAffinity != null and $pod.topologySpreadConstraints[0].topologyKey == "topology.kubernetes.io/zone"
  and $c.envFrom == [{"secretRef": {"name": "vault-env"}}, {"configMapRef": {"name": "site-env"}}]
  and $c.startupProbe == {"tcpSocket": {"port": "http"}, "periodSeconds": 7, "failureThreshold": 11}
  and $c.livenessProbe == {"httpGet": {"path": "/healthz", "port": "http"}, "periodSeconds": 13, "timeoutSeconds": 3, "failureThreshold": 4}
  and $c.readinessProbe == {"httpGet": {"path": "/readyz", "port": "http"}, "periodSeconds": 6, "timeoutSeconds": 4, "failureThreshold": 5}""",
        "pod knobs, extraEnvFrom or probe settings did not reach the Deployment",
    )
    s.jq_check(
        """
  (.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator-nginx")) as $d
  | $d.spec.template.spec as $pod
  | $d.spec.replicas == 3 and $pod.priorityClassName == "nro-critical" and $pod.nodeSelector == {"pool": "nro"}
    and ($pod.tolerations | length) == 1 and ($pod | has("affinity") | not) and ($pod | has("topologySpreadConstraints") | not)""",
        "uiProxy.replicas or the shared scheduling settings did not reach the nginx Deployment",
    )
    has(s.out, "client_max_body_size 100m;", "nginx.conf lacks the fixed client_max_body_size")
    has(s.out, "location /internal/", "nginx.conf must block /internal/ on the public side")
    has(s.out, "location = /metrics", "nginx.conf must block /metrics on the public side")

    # The production-like overlay's ingress.className and ingress.extraHosts reach the Ingress.
    s.render(files=PROD)
    has(s.out, 'ingressClassName: "nginx"')
    has(s.out, '- host: "remediation-orchestrator.internal.example.com"')
    has(s.out, "client_max_body_size 100m;")

    # The HTTPRoute sends every path (PathPrefix /) to the frontend Service; the match is not a value.
    s.render(files=ROUTE)
    s.jq_check(
        """
  [.[] | select(.kind == "HTTPRoute")][0].spec.rules == [{
    "matches": [{"path": {"type": "PathPrefix", "value": "/"}}],
    "backendRefs": [{"name": "custom-remediation-orchestrator", "port": 6787}]}]""",
        "the HTTPRoute must route PathPrefix / to the frontend Service",
    )
    s.neg(
        '{"httpRoute":{"matches":[{"path":{"type":"Exact","value":"/login"}}]}}',
        "additional properties 'matches' not allowed",
        files=ROUTE,
    )
    check.true(s.negatives >= 1, "negative coverage dropped")


def test_invalid_deployment_and_security_contexts():
    s = ChartTest()
    # Deployment strategy: Helm removes null keys rather than restoring the chart default, so the
    # schema requires both, and a null strategy or type cannot silently become the API default
    # (RollingUpdate).
    s.neg('{"deploymentStrategy":null}', "at '': missing property 'deploymentStrategy'")
    s.neg('{"deploymentStrategy":{"type":null}}', "at '/deploymentStrategy': missing property 'type'")
    s.neg('{"deploymentStrategy":{"type":null}}', "at '/deploymentStrategy': missing property 'type'", files=LOCAL)

    # The same null strategy as a --set-json override.
    s.negatives += 1
    s.helm(
        "template",
        "custom",
        s.chart,
        "-f",
        s.chart + "/" + BASE,
        "--set-json",
        "deploymentStrategy=null",
        error="at '': missing property 'deploymentStrategy'",
    )

    # The hardening baseline the README promises; the schema leaves both contexts open for additions.
    # A guard is a template rule the schema cannot express: it fails with exactly its message, which
    # is fixed text and echoes no values.
    s.guard(
        '{"securityContext":{"runAsNonRoot":false}}',
        "securityContext.runAsNonRoot must be true or unset (the container setting overrides podSecurityContext.runAsNonRoot)",
    )
    s.guard(
        '{"securityContext":{"readOnlyRootFilesystem":false}}',
        "securityContext.readOnlyRootFilesystem must be true; add writable paths with extraVolumes and extraVolumeMounts",
    )
    s.guard(
        '{"securityContext":{"readOnlyRootFilesystem":null}}',
        "securityContext.readOnlyRootFilesystem must be true; add writable paths with extraVolumes and extraVolumeMounts",
    )
    s.guard(
        '{"securityContext":{"allowPrivilegeEscalation":true}}',
        "securityContext.allowPrivilegeEscalation must be false",
    )
    for drop in [[], ["NET_RAW"], None]:
        s.guard(
            json.dumps({"securityContext": {"capabilities": {"drop": drop}}}),
            "securityContext.capabilities.drop must contain ALL; add back individual capabilities with securityContext.capabilities.add",
        )
    s.guard(
        '{"securityContext":{"seccompProfile":{"type":"Unconfined"}}}',
        "securityContext.seccompProfile.type must be RuntimeDefault or Localhost when set (the container setting overrides podSecurityContext.seccompProfile)",
    )
    s.guard('{"podSecurityContext":{"runAsNonRoot":false}}', "podSecurityContext.runAsNonRoot must be true")
    s.guard(
        '{"podSecurityContext":{"seccompProfile":null}}',
        "podSecurityContext.seccompProfile.type must be RuntimeDefault or Localhost",
    )
    s.guard(
        '{"podSecurityContext":{"seccompProfile":{"type":"Unconfined"}}}',
        "podSecurityContext.seccompProfile.type must be RuntimeDefault or Localhost",
        files=SECURE,
    )

    # A null auth.mode as a --set-json override on the secure example. Helm deletes the key
    # instead of restoring its default, so the schema must reject it rather than render
    # without an authentication mode.
    s.negatives += 1
    s.helm(
        "template",
        "custom",
        s.chart,
        "--namespace",
        "custom-namespace",
        "-f",
        s.chart + "/" + SECURE,
        "--api-versions",
        SM_API,
        "--set-json",
        "auth.mode=null",
        error="at '/auth': missing property 'mode'",
    )


def test_null_overrides_follow_schema_defaults():
    s = ChartTest()
    # Null overrides, everywhere. Every key with a chart default is required at its object level, so
    # a null override fails schema validation instead of silently dropping the default. The listed
    # exceptions accept null and render exactly like the base values. Levels and keys come from the
    # schema and values.yaml, so a newly defaulted key must be required or listed here.
    NULL_EXCEPTIONS = (
        '["nameOverride", "fullnameOverride", "podAnnotations", "extensions", "podDisruptionBudget.minAvailable"]'
    )
    null_cases = query(
        [
            "jq",
            "-c",
            "--slurpfile",
            "schema",
            (s.chart + "/values.schema.json"),
            """
  . as $defaults
  | def levels($path):
      . as $node
      | {path: $path, node: $node},
        ($node.properties // {} | to_entries[] | . as $entry
          | select($entry.value.properties != null and ($defaults | getpath($path + [$entry.key]) | type) == "object")
          | $entry.value | levels($path + [$entry.key]));
    [$schema[0] | levels([]) | .path as $path | (.node.required // []) as $required
      | .node.properties | keys_unsorted[] | . as $key
      | select($defaults | getpath($path + [$key]) != null)
      | {path: $path, key: $key, required: ($required | index($key) != null)}]""",
        ],
        query(["yq", "-o", "json", (s.chart + "/values.yaml")]),
    )
    null_unlisted = query(
        [
            "jq",
            "-c",
            "--argjson",
            "exceptions",
            NULL_EXCEPTIONS,
            """
  [.[] | select(.required | not) | (.path + [.key]) | join(".")] | sort as $optional
  | select($optional != ($exceptions | sort)) | $optional""",
        ],
        null_cases,
    )
    check.true(
        not null_unlisted,
        ("keys with a default that the schema does not require must match the null exceptions: " + null_unlisted),
    )
    check.true(int(query(["jq", "length"], null_cases)) > 100, "the null override sweep found too few keys")
    null_base = s.render()
    null_checked = 0
    for null_case in json.loads(null_cases):
        null_checked += 1
        null_override = null_override_json(null_case)
        if null_case["required"]:
            s.neg(
                null_override,
                "at '"
                + ("/" + "/".join(null_case["path"]) if null_case["path"] else "")
                + "': missing property '"
                + null_case["key"]
                + "'",
            )
        else:
            check.eq(s.render(null_override), null_base, "null exception changed the base render")
    check.true(
        null_checked == int(query(["jq", "length"], null_cases)),
        ("the null override sweep ran " + str(null_checked) + " of its cases"),
    )

    # Inside free-form Kubernetes maps null removes a default entry, for example the memory limit.
    s.render('{"resources":{"limits":null}}')
    s.deploy_jq(
        '$c.resources == {"requests": {"cpu": "250m", "memory": "512Mi"}}',
        "resources.limits: null must drop the default limit",
    )

    # Emptying the Temporal web selector would select every pod in the namespace.
    s.neg(
        '{"temporal":{"uiProxy":{"networkPolicy":{"webPodSelector":{"app.kubernetes.io/name":null,"app.kubernetes.io/component":null}}}}}',
        "at '/temporal/uiProxy/networkPolicy/webPodSelector': minProperties: got 0, want 1",
        files=PROD,
    )


def test_invalid_pdb_and_kubernetes_access():
    s = ChartTest()
    # PDB
    s.neg('{"podDisruptionBudget":{"enabled":true}}', "requires replicaCount >= 2", files=LOCAL)
    s.neg(
        '{"replicaCount":2,"podDisruptionBudget":{"enabled":true,"maxUnavailable":1}}',
        "exactly one of minAvailable or maxUnavailable",
        files=LOCAL,
    )
    s.neg(
        '{"replicaCount":2,"podDisruptionBudget":{"minAvailable":null}}',
        "exactly one of minAvailable or maxUnavailable",
        files=LOCAL,
    )
    s.neg(
        '{"podDisruptionBudget":{"enabled":"sometimes"}}',
        "at '/podDisruptionBudget/enabled': value must be one of",
        files=LOCAL,
    )

    # Kubernetes access
    s.neg('{"kubernetesAccess":{"enabled":true}}', "explicit namespace-scoped", files=LOCAL)
    s.neg(
        '{"kubernetesAccess":{"enabled":true,"rules":[{"apiGroups":[""],"resources":["*"],"verbs":["get"]}]}}',
        "wildcard",
        files=LOCAL,
    )
    s.neg(
        '{"kubernetesAccess":{"enabled":true,"rules":[{"nonResourceURLs":["/healthz"],"verbs":["get"]}]}}',
        "nonResourceURLs",
        files=LOCAL,
    )


def test_invalid_extra_env_and_volumes():
    s = ChartTest()
    # extra env and volumes
    s.neg(
        '{"extraEnv":[{"name":"MAESTRO_REQUIRE_UI_AUTH","value":"false"}]}', "MAESTRO_ prefix is reserved", files=LOCAL
    )
    s.neg('{"extraEnv":[{"name":"TOKEN","value":"1"},{"name":"TOKEN","value":"2"}]}', "duplicate name", files=LOCAL)
    s.neg('{"extraVolumes":[{"name":"config","emptyDir":{}}]}', "reserved by the chart", files=LOCAL)
    s.neg(
        '{"extraVolumes":[{"name":"certs","emptyDir":{}}],"extraVolumeMounts":[{"name":"certs","mountPath":"/etc"}]}',
        "overlaps chart-managed path",
        files=LOCAL,
    )
    s.neg('{"extraVolumeMounts":[{"name":"nope","mountPath":"/nope"}]}', "not listed in extraVolumes", files=LOCAL)
