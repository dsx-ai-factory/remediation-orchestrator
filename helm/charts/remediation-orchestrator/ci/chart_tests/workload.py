# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check rendered workload settings and the guards that keep them valid.

The chart CI runner imports these tests for pod configuration and disruption
budgets, including a schema-driven sweep of null overrides to chart defaults.
"""

import glob
import json

from nrotest.chart import (
    BASE,
    LOCAL,
    PROD,
    ROUTE,
    SECURE,
    SM_API,
    ChartTest,
    config_toml,
    has_kind,
    lacks_kind,
    normalize,
    query,
)
from nrotest.helpers import check, has, mkdir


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


def test_workload_identity_and_stateful_replica_dns():
    s = ChartTest()
    s.render()
    s.jq_check(
        '''
  [.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator")] as $main
  | [.[] | select(.kind == "StatefulSet" or (.kind == "Service" and .metadata.name == "custom-remediation-orchestrator-replicas"))] as $stateful
  | ($main | length) == 1 and ($stateful | length) == 0
    and $main[0].spec.selector.matchLabels == {"app.kubernetes.io/name": "remediation-orchestrator", "app.kubernetes.io/instance": "custom", "app.kubernetes.io/component": "remediation-orchestrator"}
    and $main[0].spec.strategy.type == "Recreate"''',
        "the native Deployment default and selector must remain unchanged",
    )
    selector = {"app.kubernetes.io/name": "remediation-orchestrator", "app.kubernetes.io/instance": "custom"}
    s.render(json.dumps({"workload": {"selectorLabels": selector}}))
    s.jq_check(
        '''
  (.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator")) as $w
  | (.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator")) as $s
  | $w.spec.selector.matchLabels as $sel
  | $sel == {"app.kubernetes.io/name":"remediation-orchestrator","app.kubernetes.io/instance":"custom"}
    and $s.spec.selector == ($sel + {"app.kubernetes.io/component":"remediation-orchestrator"})
    and $w.spec.template.metadata.labels["app.kubernetes.io/component"] == "remediation-orchestrator"''',
        "an existing Deployment selector without component must remain expressible",
    )
    s.render(
        json.dumps(
            {
                "workload": {
                    "kind": "StatefulSet",
                    "selectorLabels": {
                        **selector,
                        "example.com/replica-mode": "stable",
                    },
                },
                "replicaCount": 2,
                "extensions": {"peer": {"ports": [{"name": "peer", "containerPort": 9876}]}},
                "extraEnv": [{"name": "POD_NAME", "valueFrom": {"fieldRef": {"fieldPath": "metadata.name"}}}],
            }
        )
    )
    s.jq_check(
        """
  (.[] | select(.kind == "StatefulSet" and .metadata.name == "custom-remediation-orchestrator")) as $w
  | (.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator-replicas")) as $s
  | [.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator")] as $old
  | $w.spec.template as $pod | $w.spec.selector.matchLabels as $selector
  | ($selector | keys) as $keys
  | ($old | length) == 0 and $w.spec.replicas == 2
    and ($w.spec | has("strategy") | not) and $w.spec.podManagementPolicy == "Parallel"
    and $w.spec.serviceName == $s.metadata.name and $s.spec.clusterIP == "None"
    and $s.spec.publishNotReadyAddresses == true
    and $s.spec.selector == {"app.kubernetes.io/name":"remediation-orchestrator", "app.kubernetes.io/instance":"custom", "app.kubernetes.io/component":"remediation-orchestrator"}
    and ($keys | all(. as $key | $pod.metadata.labels[$key] == $selector[$key]))
    and $pod.metadata.labels["app.kubernetes.io/component"] == "remediation-orchestrator"
    and ($s.spec.ports | map({name, port, targetPort}) | sort_by(.name)) ==
      [{"name":"http","port":6787,"targetPort":"http"},{"name":"peer","port":9876,"targetPort":"peer"}]
    and ($pod.spec.containers[0].ports | map(.name)) == ["http", "peer"]
    and ($pod.spec.containers[0].env | any(.name == "POD_NAME" and .valueFrom.fieldRef.fieldPath == "metadata.name"))
    and ($pod.spec.containers[0].env | any(.name == "MAESTRO_DB_CONNECTION_STRING" and .valueFrom.secretKeyRef.name == "remediation-orchestrator-database"))
    and ($pod.spec.containers[0].readinessProbe.httpGet.port == "http")
    and ($pod.spec.serviceAccountName == "custom-remediation-orchestrator")""",
        "StatefulSet and headless governing Service must agree on identity, ports and pod configuration",
    )
    s.render(json.dumps({"workload": {"kind": "StatefulSet"}, "extensions": {"single": {"singleReplica": True}}}))
    s.jq_check(
        '[.[] | select(.kind == "StatefulSet" and .spec.replicas == 1)] | length == 1',
        "a single-replica extension must work with a single-pod StatefulSet",
    )
    boundary = "a" + "-._" * 20 + "-z"
    for kind in ("Deployment", "StatefulSet"):
        s.render(
            json.dumps(
                {
                    "workload": {
                        "kind": kind,
                        "selectorLabels": {**selector, "example.com/empty": "", "example.com/boundary": boundary},
                    }
                }
            )
        )
        s.jq_check(
            """(.[] | select(.kind == $kind and .metadata.name == "custom-remediation-orchestrator"))
  | .spec.selector.matchLabels["example.com/empty"] == ""
    and .spec.selector.matchLabels["example.com/boundary"] == $boundary""",
            "empty and 63-character Kubernetes label values must render on either workload",
            args=("--arg", "kind", kind, "--arg", "boundary", boundary),
        )
    for value in ("invalid label value", "bad!value", "-start", "end-", "a" * 64):
        s.neg(
            json.dumps({"workload": {"selectorLabels": {**selector, "example.com/identity": value}}}),
            'workload.selectorLabels value for "example.com/identity"',
        )
    for invalid, message in [
        ({"workload": {"kind": "DaemonSet"}}, "value must be one of"),
        (
            {"workload": {"kind": "StatefulSet"}, "deploymentStrategy": {"type": "RollingUpdate"}},
            "deploymentStrategy applies only to workload.kind=Deployment",
        ),
        (
            {"workload": {"selectorLabels": {"example.com/mode": "stable"}}},
            "workload.selectorLabels must include the chart's app.kubernetes.io/name and app.kubernetes.io/instance labels",
        ),
        (
            {"workload": {"selectorLabels": {**selector, "app.kubernetes.io/component": "other"}}},
            "workload.selectorLabels app.kubernetes.io/component must be remediation-orchestrator",
        ),
    ]:
        s.neg(json.dumps(invalid), message)


def test_call_home_and_extension_shapes_render_from_source_and_archive():
    # Supporting Secrets and backing services are supplied by the installer.
    common_toml = """[modules.mqtt]
    client_id = "{env:EVENT_BUS_CLIENT_ID}"
    client_secret_path = "/etc/example/event-bus/client-secret"
    [modules.llm]
    api_key = "{env:INFERENCE_HUB_API_KEY}"
    [modules.agent]
    """
    multi_toml = """[modules.nico]
    agent_client_cert_path = "/etc/example/relay-client/tls.crt"
    agent_client_key_path = "/etc/example/relay-client/tls.key"
    agent_root_ca_path = "/etc/example/relay-client/ca.crt"
    """
    single_toml = """[modules.nico]
    agent_client_cert_path = "/etc/example/relay-client/tls.crt"
    agent_client_key_path = "/etc/example/relay-client/tls.key"
    agent_root_ca_path = "/etc/example/relay-client/ca.crt"
    admin_client_cert_path = "/etc/example/nico-admin/tls.crt"
    admin_client_key_path = "/etc/example/nico-admin/tls.key"
    admin_root_ca_path = "/etc/example/nico-admin-ca/ca.crt"
    """
    identity = {"app.kubernetes.io/name": "remediation-orchestrator", "app.kubernetes.io/instance": "custom"}
    traffic = {**identity, "app.kubernetes.io/component": "remediation-orchestrator"}
    common_values = {
        "auth": {"siteAdminGroups": ["example-administrators"]},
        "database": {"existingSecret": "example-database"},
        "temporal": {
            "address": "temporal.example.org:7233",
            "namespace": "example",
            "auth": {
                "mode": "mtls",
                "mtls": {"existingSecret": "example-temporal-client", "serverName": "temporal.example.org"},
            },
        },
        "telemetry": {"metricsEndpoint": "collector.example.org:4318", "tracesEndpoint": "collector.example.org:4318"},
        "metrics": {"serviceMonitor": {"enabled": True}},
        "networkPolicy": {"enabled": True, "ingressPeers": [{"podSelector": {"matchLabels": {"app": "gateway"}}}]},
    }
    for kind, replicas, selector, toml in (
        ("StatefulSet", 2, {**identity, "example.org/replica-mode": "stable"}, multi_toml),
        ("Deployment", 1, identity, single_toml),
    ):
        s = ChartTest()
        credential_names = ("EVENT_BUS_CLIENT_ID", "INFERENCE_HUB_API_KEY")
        volume_names = ("event-bus", "relay-client")
        domain = (
            "custom-remediation-orchestrator-replicas.custom-namespace.svc.cluster.local"
            if kind == "StatefulSet"
            else "example.org"
        )
        callhome_env = [
            {"name": "MAESTRO_ENABLE_AGENT_CALL_HOME", "value": "true"},
            {"name": "MAESTRO_AGENT_CALL_HOME_LISTEN_PORT", "value": "9876"},
            {"name": "MAESTRO_AGENT_CALL_HOME_REPLICA_DNS_DOMAIN", "value": domain},
            {"name": "MAESTRO_AGENT_CALL_HOME_TRUST_DOMAIN", "value": "example.org"},
        ] + [
            {"name": "MAESTRO_AGENT_CALL_HOME_TLS_" + name + "_FILE", "value": "/etc/example/callhome/" + file}
            for name, file in (("CERT", "tls.crt"), ("KEY", "tls.key"), ("CA", "ca.crt"))
        ]
        if kind == "StatefulSet":
            callhome_env += [
                {
                    "name": "MAESTRO_AGENT_CALL_HOME_REPLICA_ID",
                    "valueFrom": {"fieldRef": {"fieldPath": "metadata.name"}},
                },
                {"name": "MAESTRO_AGENT_CALL_HOME_REPLICA_TLS_SERVER_NAME", "value": "callhome.example.org"},
            ]
        else:
            callhome_env.append({"name": "MAESTRO_AGENT_CALL_HOME_REPLICA_ID", "value": "example-replica"})
            volume_names += ("nico-admin",)
        values = {
            **common_values,
            "replicaCount": replicas,
            "workload": {"kind": kind, "selectorLabels": selector},
            "config": {"toml": common_toml + toml},
            "extensions": {
                "callhome": {
                    "env": callhome_env,
                    "ports": [
                        {
                            "name": "callhome",
                            "containerPort": 9876,
                            "ingressFrom": "portPeers",
                            "ingressPeers": [
                                {"podSelector": {"matchLabels": {"app": "gateway"}}},
                                {"podSelector": {"matchLabels": traffic}},
                            ],
                        }
                    ],
                    "volumes": [{"name": "callhome-tls", "secret": {"secretName": "example-callhome-tls"}}],
                    "volumeMounts": [{"name": "callhome-tls", "mountPath": "/etc/example/callhome", "readOnly": True}],
                }
            },
            "extraEnv": [
                {
                    "name": name,
                    "valueFrom": {"secretKeyRef": {"name": "example-module-credentials", "key": name.lower()}},
                }
                for name in credential_names
            ],
            "extraVolumes": [{"name": name, "secret": {"secretName": "example-" + name}} for name in volume_names]
            + (
                [{"name": "nico-admin-ca", "configMap": {"name": "example-nico-admin-ca"}}]
                if kind == "Deployment"
                else []
            ),
            "extraVolumeMounts": [
                {"name": name, "mountPath": "/etc/example/" + name, "readOnly": True} for name in volume_names
            ]
            + (
                [{"name": "nico-admin-ca", "mountPath": "/etc/example/nico-admin-ca", "readOnly": True}]
                if kind == "Deployment"
                else []
            ),
        }
        override = json.dumps(values)
        s.render(override)
        parsed = json.loads(s.toml_json(config_toml(s.out)))
        check.eq(parsed["modules"]["mqtt"]["client_id"], "{env:EVENT_BUS_CLIENT_ID}")
        check.eq(parsed["modules"]["mqtt"]["client_secret_path"], "/etc/example/event-bus/client-secret")
        check.eq(parsed["modules"]["nico"]["agent_client_cert_path"], "/etc/example/relay-client/tls.crt")
        check.eq(parsed["modules"]["nico"]["agent_client_key_path"], "/etc/example/relay-client/tls.key")
        check.eq(parsed["modules"]["nico"]["agent_root_ca_path"], "/etc/example/relay-client/ca.crt")
        check.eq(parsed["modules"]["llm"]["api_key"], "{env:INFERENCE_HUB_API_KEY}")
        if kind == "Deployment":
            check.eq(parsed["modules"]["nico"]["admin_client_cert_path"], "/etc/example/nico-admin/tls.crt")
            check.eq(parsed["modules"]["nico"]["admin_client_key_path"], "/etc/example/nico-admin/tls.key")
            check.eq(parsed["modules"]["nico"]["admin_root_ca_path"], "/etc/example/nico-admin-ca/ca.crt")
        s.jq_check(
            """(.[] | select(.kind == $kind and .metadata.name == "custom-remediation-orchestrator")) as $w
  | (.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator")) as $service
  | (.[] | select(.kind == "ServiceMonitor" and .metadata.name == "custom-remediation-orchestrator")) as $monitor
  | (.[] | select(.kind == "NetworkPolicy" and .metadata.name == "custom-remediation-orchestrator")) as $policy
  | [.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator-replicas")] as $governing
  | $w.spec.template.spec.containers[0] as $container
  | $w.spec.template.metadata.labels as $labels
  | $w.spec.selector.matchLabels == $selector and $w.spec.replicas == $replicas
    and ($selector | to_entries | all(. as $pair | $labels[$pair.key] == $pair.value))
    and $service.spec.selector == $traffic and $policy.spec.podSelector.matchLabels == $traffic
    and $monitor.spec.selector.matchLabels == $traffic
    and ([ $policy.spec.ingress[] | select(.ports | any(.port == 9876)) ] | length) == 1
    and ([ $policy.spec.ingress[] | select(.ports | any(.port == 9876)) | .from ][0]) ==
      [{"podSelector":{"matchLabels":{"app":"gateway"}}}, {"podSelector":{"matchLabels":$traffic}}]
    and ([ $policy.spec.ingress[] | select(.ports | any(.port == 6787)) ] | length) == 1
    and ([ $policy.spec.ingress[] | select(.ports | any(.port == 6787)) | .from ][0]) ==
      [{"podSelector":{"matchLabels":{"app":"gateway"}}}]
    and ($container.ports | any(.name == "callhome" and .containerPort == 9876))
    and ($container.env | any(.name == "MAESTRO_ENABLE_AGENT_CALL_HOME" and .value == "true"))
    and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_LISTEN_PORT" and .value == "9876"))
    and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_ID" and
        (if $kind == "StatefulSet" then .valueFrom.fieldRef.fieldPath == "metadata.name" and (has("value") | not)
         else .value == "example-replica" and (has("valueFrom") | not) end)))
    and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_DNS_DOMAIN" and .value == $domain))
    and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_TRUST_DOMAIN" and .value == "example.org"))
    and (if $kind == "StatefulSet" then
        ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_TLS_SERVER_NAME" and .value == "callhome.example.org"))
      else ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_TLS_SERVER_NAME") | not) end)
    and ([["CERT", "tls.crt"], ["KEY", "tls.key"], ["CA", "ca.crt"]] | all(. as $tls
        | $container.env | any(.name == ("MAESTRO_AGENT_CALL_HOME_TLS_" + $tls[0] + "_FILE")
          and .value == ("/etc/example/callhome/" + $tls[1]))))
    and ($container.volumeMounts | any(.name == "callhome-tls" and .mountPath == "/etc/example/callhome" and .readOnly))
    and ($w.spec.template.spec.volumes | any(.name == "callhome-tls" and .secret.secretName == "example-callhome-tls"))
    and ($container.env | any(.name == "MAESTRO_DB_CONNECTION_STRING" and .valueFrom.secretKeyRef.name == "example-database"))
    and ($container.env | any(.name == "MAESTRO_OPEN_TELEMETRY_METRICS_DESTINATION" and .value == "collector.example.org:4318"))
    and ($credentials | all(. as $name | $container.env
        | any(.name == $name and .valueFrom.secretKeyRef.name == "example-module-credentials")))
    and ($container.env | any(.name == "MAESTRO_AUTHORIZATION_PROVIDER" and .value == "rbac"))
    and ($container.env | any(.name == "MAESTRO_SITE_ADMIN_GROUPS" and .value == "example-administrators"))
    and ($container.env | any(.name == "MAESTRO_TEMPORAL_URI" and .value == "temporal.example.org:7233"))
    and ($container.env | any(.name == "MAESTRO_TEMPORAL_TLS_SERVER_NAME" and .value == "temporal.example.org"))
    and ($w.spec.template.spec.volumes | any(.name == "temporal-tls" and .secret.secretName == "example-temporal-client"))
    and ($volumes | all(. as $name | $container.volumeMounts
        | any(.name == $name and .mountPath == ("/etc/example/" + $name) and .readOnly)))
    and ($volumes | all(. as $name | $w.spec.template.spec.volumes
        | any(.name == $name and .secret.secretName == ("example-" + $name))))
    and (if $kind == "Deployment" then
      ($w.spec.template.spec.volumes | any(.name == "nico-admin-ca" and .configMap.name == "example-nico-admin-ca"))
      and ($container.volumeMounts | any(.name == "nico-admin-ca" and .mountPath == "/etc/example/nico-admin-ca" and .readOnly))
      else ($w.spec.template.spec.volumes | any(.name == "nico-admin-ca") | not) end)
    and ($governing | length) == (if $kind == "StatefulSet" then 1 else 0 end)
    and ($governing | all(.spec.clusterIP == "None" and .spec.selector == $traffic
          and .metadata.name == $w.spec.serviceName
          and (.spec.ports | any(.name == "callhome" and .port == 9876))))
    and (if $kind == "StatefulSet" then
          $domain == ($governing[0].metadata.name + ".custom-namespace.svc.cluster.local")
          and ($w.metadata.name + "-0." + $domain) ==
            "custom-remediation-orchestrator-0.custom-remediation-orchestrator-replicas.custom-namespace.svc.cluster.local"
         else $domain == "example.org" end)""",
            "complete module, credential, port and identity shape must render together",
            args=(
                "--arg",
                "kind",
                kind,
                "--argjson",
                "replicas",
                str(replicas),
                "--argjson",
                "selector",
                json.dumps(selector),
                "--argjson",
                "traffic",
                json.dumps(traffic),
                "--argjson",
                "credentials",
                json.dumps(credential_names),
                "--argjson",
                "volumes",
                json.dumps(volume_names),
                "--arg",
                "domain",
                domain,
            ),
        )
        source = s.out
        mkdir(s.tmp + "/package")
        s.helm("package", s.chart, "--destination", s.tmp + "/package")
        archive = glob.glob(s.tmp + "/package/*.tgz")[0]
        s.helm(
            "template",
            "custom",
            archive,
            "--namespace",
            "custom-namespace",
            *s._values_args(BASE, override, "packaged.json"),
            "--api-versions",
            SM_API,
        )
        check.eq(normalize(s.out), source, "packaged render differs from source for " + kind)

    s.neg(
        json.dumps({"extraEnv": [{"name": "MAESTRO_ENABLE_AGENT_CALL_HOME", "value": "true"}]}),
        "extraEnv cannot set MAESTRO_ENABLE_AGENT_CALL_HOME",
    )


def test_server_selectors_target_only_server_pods_and_service():
    s = ChartTest()
    identity = {"app.kubernetes.io/name": "remediation-orchestrator", "app.kubernetes.io/instance": "custom"}
    component = {**identity, "app.kubernetes.io/component": "remediation-orchestrator"}
    for name, expected, override in [
        ("deployment-default", component, {}),
        ("deployment-existing-selector", identity, {"workload": {"selectorLabels": identity}}),
        ("stateful-default", component, {"workload": {"kind": "StatefulSet"}}),
        (
            "stateful-existing-selector",
            {**identity, "example.com/replica-mode": "stable"},
            {"workload": {"kind": "StatefulSet", "selectorLabels": {**identity, "example.com/replica-mode": "stable"}}},
        ),
    ]:
        s.render(json.dumps(override), files=PROD)
        s.jq_check(
            """
  [.[] | select((.kind == "Deployment" or .kind == "StatefulSet")
                and .metadata.name == "custom-remediation-orchestrator")] as $servers
  | $servers[0] as $server
  | (.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator")) as $service
  | [.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator-replicas")] as $replicas
  | (.[] | select(.kind == "ServiceMonitor" and .metadata.name == "custom-remediation-orchestrator")) as $monitor
  | (.[] | select(.kind == "NetworkPolicy" and .metadata.name == "custom-remediation-orchestrator")) as $policy
  | (.[] | select(.kind == "PodDisruptionBudget" and .metadata.name == "custom-remediation-orchestrator")) as $budget
  | $server.spec.selector.matchLabels as $selector
  | {"app.kubernetes.io/name":"remediation-orchestrator", "app.kubernetes.io/instance":"custom", "app.kubernetes.io/component":"remediation-orchestrator"} as $traffic
  | ([.[] | select(.kind == "Service")
         | select(.metadata.labels as $labels | $monitor.spec.selector.matchLabels
             | to_entries | all(. as $pair | $labels[$pair.key] == $pair.value))
         | .metadata.name] | sort) as $scraped
  | ([.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator-nginx")
         | .spec.template.metadata.labels] +
     [.[] | select(.kind == "Pod" and .metadata.name == "custom-remediation-orchestrator-test-status")
         | .metadata.labels]) as $otherPods
  | ($servers | length) == 1 and $scraped == ["custom-remediation-orchestrator"]
    and $selector == $expected
    and ($server.kind != "Deployment" or $server.spec.strategy.type == "Recreate")
    and $service.spec.selector == $traffic
    and $policy.spec.podSelector.matchLabels == $traffic
    and $budget.spec.selector.matchLabels == $traffic
    and ($selector | to_entries | all(. as $pair | $server.spec.template.metadata.labels[$pair.key] == $pair.value))
    and ($traffic | to_entries | all(. as $pair | $server.spec.template.metadata.labels[$pair.key] == $pair.value))
    and ($otherPods | length) == 2
    and ($otherPods | all(. as $labels | $traffic | to_entries
        | any(. as $pair | $labels[$pair.key] != $pair.value)))
    and ($replicas | length) == (if $server.kind == "StatefulSet" then 1 else 0 end)
    and ($replicas | all(.spec.selector == $traffic and .metadata.labels["app.kubernetes.io/component"] == "replicas"))""",
            name + ": immutable workload identity, server traffic and metrics selectors must agree",
            args=("--argjson", "expected", json.dumps(expected)),
        )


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
    "timeouts": {"request": "60s"},
    "backendRefs": [{"name": "custom-remediation-orchestrator", "port": 6787}]}]""",
        "the HTTPRoute must route PathPrefix / to the frontend Service",
    )
    s.neg(
        '{"httpRoute":{"matches":[{"path":{"type":"Exact","value":"/login"}}]}}',
        "additional properties 'matches' not allowed",
        files=ROUTE,
    )
    check.true(s.negatives >= 1, "negative coverage dropped")


def test_status_test_pod_outlasts_network_policy_admission():
    # The test Pod must retry a refused connection: a CNI can admit its IP only after it has started.
    s = ChartTest()
    s.render()
    s.jq_check(
        """([.[] | select(.kind == "Pod")] | length) == 1
  and (.[] | select(.kind == "Pod") | .spec
    | .containers[0].args as $args
    | ($args | index("--retry-connrefused")) != null
      and ($args[($args | index("--retry")) + 1] | tonumber) * ($args[($args | index("--retry-delay")) + 1] | tonumber) >= ($args[($args | index("--retry-max-time")) + 1] | tonumber)
      and ($args[($args | index("--retry-max-time")) + 1] | tonumber) + ($args[($args | index("--max-time")) + 1] | tonumber) < .activeDeadlineSeconds
      and ($args[-1] | endswith("/status")))""",
        "the status test Pod must retry refused connections within its deadline",
    )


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


HARDENED = {"readOnlyRootFilesystem": True, "allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}}


def test_extra_containers():
    s = ChartTest()
    s.render()
    s.deploy_jq(
        '($pod | has("initContainers") | not) and ($pod.containers | map(.name)) == ["remediation-orchestrator"]',
        "default pod gained extra containers",
    )
    values = {
        "extraVolumes": [{"name": "shared", "emptyDir": {}}],
        "extraInitContainers": [
            {"name": "prepare", "image": "busybox:1.36", "securityContext": HARDENED},
        ],
        "extraContainers": [
            {
                "name": "shipper",
                "image": "busybox:1.36",
                "securityContext": HARDENED,
                "volumeMounts": [{"name": "shared", "mountPath": "/shared"}],
            },
        ],
    }
    s.render(json.dumps(values))
    s.deploy_jq(
        '($pod.initContainers | map(.name)) == ["prepare"]'
        ' and ($pod.containers | map(.name)) == ["remediation-orchestrator", "shipper"]'
        ' and $pod.containers[1].volumeMounts == [{"name": "shared", "mountPath": "/shared"}]',
        "extra containers did not render as written",
    )


def test_invalid_extra_containers():
    s = ChartTest()

    def one(field, container):
        return json.dumps({field: [container]})

    for field in ["extraInitContainers", "extraContainers"]:
        at = field + "[0]"
        s.guard(
            one(field, {"name": "remediation-orchestrator", "image": "x", "securityContext": HARDENED}),
            at + " name remediation-orchestrator is already used by the chart; rename it",
        )
        s.neg(one(field, {"name": "side", "image": "x"}), "missing property 'securityContext'")
        s.neg(one(field, {"name": "Side", "image": "x", "securityContext": HARDENED}), "/" + field + "/0/name")
        s.guard(
            one(
                field, {"name": "side", "image": "x", "securityContext": {**HARDENED, "readOnlyRootFilesystem": False}}
            ),
            at
            + ".securityContext.readOnlyRootFilesystem must be true; add writable paths with extraVolumes and "
            + at
            + ".volumeMounts",
        )
        s.guard(
            one(
                field, {"name": "side", "image": "x", "securityContext": {**HARDENED, "allowPrivilegeEscalation": True}}
            ),
            at + ".securityContext.allowPrivilegeEscalation must be false",
        )
        s.guard(
            one(field, {"name": "side", "image": "x", "securityContext": {**HARDENED, "capabilities": {"drop": []}}}),
            at
            + ".securityContext.capabilities.drop must contain ALL; add back individual capabilities with "
            + at
            + ".securityContext.capabilities.add",
        )
        s.guard(
            one(field, {"name": "side", "image": "x", "securityContext": {**HARDENED, "runAsNonRoot": False}}),
            at + ".securityContext.runAsNonRoot must be true or unset (the container setting overrides "
            "podSecurityContext.runAsNonRoot)",
        )
        s.guard(
            one(
                field,
                {
                    "name": "side",
                    "image": "x",
                    "securityContext": {**HARDENED, "seccompProfile": {"type": "Unconfined"}},
                },
            ),
            at + ".securityContext.seccompProfile.type must be RuntimeDefault or Localhost when set (the container "
            "setting overrides podSecurityContext.seccompProfile)",
        )
    s.guard(
        json.dumps(
            {
                "extraInitContainers": [{"name": "side", "image": "x", "securityContext": HARDENED}],
                "extraContainers": [{"name": "side", "image": "x", "securityContext": HARDENED}],
            }
        ),
        "extraContainers[0] name side is already used by extraInitContainers[0]; rename it",
    )
