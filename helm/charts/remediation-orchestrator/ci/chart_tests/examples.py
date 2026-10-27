# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check example values, derived defaults, and deterministic chart rendering.

The chart CI runner imports these tests to verify that documented deployment
examples produce the expected resources and application configuration.
"""

import glob

from nrotest.chart import (
    BASE,
    LOCAL,
    PROD,
    ROUTE,
    SECURE,
    SM_API,
    ChartTest,
    env_line,
    has_env,
    has_kind,
    kinds,
    lacks_kind,
    normalize,
)
from nrotest.helpers import check, has, lacks


def test_lint_and_determinism():
    s = ChartTest()
    for files in [
        LOCAL,
        SECURE,
        BASE,
        PROD,
        ROUTE,
        (BASE + " ci/lint-development.yaml"),
        (BASE + " ci/lint-extensions.yaml"),
    ]:
        args = ["lint", "--strict", s.chart]
        for name in files.split():
            args += ["-f", (s.chart + "/" + name)]
        s.helm(*args)
        first = s.render(files=files)
        s.render(files=files)
        check.true(first == s.out, ("Render is nondeterministic for " + files))


def test_local_example():
    s = ChartTest()
    local_out = s.render(files=LOCAL)
    has(local_out, 'image: "remediation-orchestrator:local"')
    has(local_out, "imagePullPolicy: Never")
    check.eq(sorted(set(kinds(local_out))), ["ConfigMap", "Deployment", "Pod", "Service", "ServiceAccount"])
    has(local_out, "strategy:\n    type: Recreate")
    has(local_out, "automountServiceAccountToken: false")
    for pair in [
        "MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS=true",
        "MAESTRO_DISABLE_NVPROXY_AUTH=true",
        "MAESTRO_ENABLE_OIDC_AUTH=false",
        "MAESTRO_ENABLE_TELEPORT_AUTH=false",
        "MAESTRO_REQUIRE_UI_AUTH=false",
        "MAESTRO_AUTHORIZATION_PROVIDER=none",
        "MAESTRO_HOST=localhost:6787",
        "MAESTRO_ENVIRONMENT_ID=local",
        "MAESTRO_LOAD_SCRIPTS_FROM_FOLDER=",
        "MAESTRO_LOAD_LATEST_SCRIPTS_AT_STARTUP=",
    ]:
        name, value = pair.split("=", 1)
        has_env(local_out, name, value)
    lacks(local_out, "MAESTRO_DB_POOL_MAX_CONNECTIONS")
    lacks(local_out.split("kind: Pod", 1)[0], "path: /status", "Deep status must not be a workload probe")
    has(local_out, 'temporal_ui_base_url = "http://localhost:8080/namespaces/default/"')

    # Scripts are deployed through the bundle API, never mounted into the pod.
    lacks(local_out, "run_maintenance_demo")
    lacks(local_out, "/var/remediation-orchestrator/scripts")
    s.toml_check(
        '. == {"temporal_ui_base_url": "http://localhost:8080/namespaces/default/", "csp": "example-provider", "datacenter": "local"}',
        text=local_out,
    )
    has(local_out, "readOnlyRootFilesystem: true")
    has(local_out, "RuntimeDefault")


def test_secure_example():
    s = ChartTest()
    secure = s.render(files=SECURE)
    for kind in ["Ingress", "ServiceMonitor", "PodDisruptionBudget", "NetworkPolicy"]:
        has_kind(secure, kind)
    lacks_kind(secure, "HTTPRoute")
    has_env(secure, "MAESTRO_AUTHORIZATION_PROVIDER", "rbac")
    has_env(secure, "MAESTRO_AUTH_REDIRECT_URL", "https://remediation-orchestrator.example.com/auth/callback")
    has_env(secure, "MAESTRO_DEX_ISSUER_URL", "https://remediation-orchestrator.example.com/auth/dex")
    has_env(secure, "MAESTRO_HOST", "remediation-orchestrator.example.com")
    has_env(secure, "MAESTRO_ENVIRONMENT_ID", "production")
    has_env(secure, "MAESTRO_SITE_ADMIN_GROUPS", "remediation-orchestrator-administrators")
    has(secure, 'secretName: "remediation-orchestrator-temporal-client"')
    has(secure, 'image: "registry.example.com/team/remediation-orchestrator@sha256:')
    lacks(secure, "run_maintenance_demo")
    has(secure, '- host: "remediation-orchestrator.example.com"')
    has(secure, 'secretName: "remediation-orchestrator-tls"')
    has(secure, "custom-namespace.svc:6787/status")
    has(secure, "path: /metrics")
    has(secure, "port: http")
    has(secure, "minAvailable: 1")
    has(secure, "temporal_ui_base_url")
    lacks(secure, "custom-remediation-orchestrator-nginx", "proxy is off by default")
    s.toml_check('.csp == "example-provider" and .datacenter == "production"', text=secure)
    s.toml_check('.temporal_ui_base_url | startswith("https://")', text=secure)
    s.toml_check('has("environments") | not', text=secure)

    # The enabled ServiceMonitor's Prometheus can reach the http port it scrapes: one peer pairs
    # the monitoring namespace with the Prometheus pods, rather than admitting either alone.
    s.jq_check(
        """
  [.[] | select(.kind == "NetworkPolicy")] as $policies
  | ($policies | length) == 1
  and ($policies[0].spec.ingress[0].ports == [{"port": 6787, "protocol": "TCP"}])
  and ([$policies[0].spec.ingress[0].from[]
        | select(.namespaceSelector.matchLabels["kubernetes.io/metadata.name"] == "monitoring")]
       == [{"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": "monitoring"}},
            "podSelector": {"matchLabels": {"app.kubernetes.io/name": "prometheus"}}}])
  and ((.[] | select(.kind == "ServiceMonitor") | .spec.endpoints[0].port) == "http")
""",
        "the secure example must admit its Prometheus scrape peer on the http port",
        text=secure,
    )


def test_callhome_example_source_and_archive():
    s = ChartTest()
    files = SECURE + " examples/callhome.yaml"
    source = s.render(files=files)
    s.jq_check(
        """
  (.[] | select(.kind == "StatefulSet" and .metadata.name == "custom-remediation-orchestrator")) as $workload
  | (.[] | select(.kind == "Service" and .metadata.name == "custom-remediation-orchestrator-replicas")) as $service
  | (.[] | select(.kind == "NetworkPolicy" and .metadata.name == "custom-remediation-orchestrator")) as $policy
  | $workload.spec.template.spec as $pod
  | $pod.containers[0] as $container
  | {"app.kubernetes.io/name":"remediation-orchestrator", "app.kubernetes.io/instance":"custom",
     "app.kubernetes.io/component":"remediation-orchestrator"} as $server
  | {"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"gateway-system"}},
     "podSelector":{"matchLabels":{"app":"gateway"}}} as $gateway
  | ($workload.spec.replicas == 2 and $workload.spec.podManagementPolicy == "Parallel"
     and $workload.spec.serviceName == $service.metadata.name and $service.spec.clusterIP == "None"
     and $service.spec.selector == $server and $policy.spec.podSelector.matchLabels == $server
     and ($container.ports | any(.name == "callhome" and .containerPort == 9876))
     and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_LISTEN_PORT" and .value == "9876"))
     and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_ID"
          and .valueFrom.fieldRef.fieldPath == "metadata.name"))
     and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_DNS_DOMAIN"
          and .value == "custom-remediation-orchestrator-replicas.custom-namespace.svc.cluster.local"))
     and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_REPLICA_TLS_SERVER_NAME"
          and .value == "callhome.example.org"))
     and ($container.env | any(.name == "MAESTRO_AGENT_CALL_HOME_TRUST_DOMAIN" and .value == "example.org"))
     and (["CERT", "KEY", "CA"] | all(. as $key | $container.env
          | any(.name == ("MAESTRO_AGENT_CALL_HOME_TLS_" + $key + "_FILE")
                and .value == ("/etc/example/callhome/" +
                  (if $key == "CERT" then "tls.crt" elif $key == "KEY" then "tls.key" else "ca.crt" end)))))
     and ($container.volumeMounts | any(.name == "callhome-tls" and .mountPath == "/etc/example/callhome" and .readOnly))
     and ($pod.volumes | any(.name == "callhome-tls" and .secret.secretName == "example-callhome-tls"))
     and ([ $policy.spec.ingress[] | select(.ports | any(.port == 9876)) ] | length) == 1
     and ([ $policy.spec.ingress[] | select(.ports | any(.port == 9876)) | .from ][0]) ==
         [$gateway, {"podSelector":{"matchLabels":$server}}]
     and ([ $policy.spec.ingress[] | select(.ports | any(.port == 6787)) | .from ][0]
          | index({"podSelector":{"matchLabels":$server}}) == null))""",
        "the documented peer route, Secret and replica identity must render together",
        text=source,
    )
    s.helm("package", s.chart, "--destination", s.tmp)
    archive = glob.glob(s.tmp + "/remediation-orchestrator-*.tgz")[0]
    s.helm(
        "template",
        "custom",
        archive,
        "--namespace",
        "custom-namespace",
        *s._values_args(files, "{}", "callhome.json"),
        "--api-versions",
        SM_API,
    )
    check.eq(normalize(s.out), source, "packaged call-home example differs from source")


def test_derived_values_and_defaults():
    s = ChartTest()
    base = s.render()
    has_env(base, "MAESTRO_ENVIRONMENT_ID", "custom")
    has_env(base, "MAESTRO_DEX_ISSUER_URL", "https://remediation-orchestrator.example.com/auth/dex")
    lacks_kind(base, "Ingress")
    lacks_kind(base, "PodDisruptionBudget")
    lacks(base, "temporal_ui_base_url", "no uiUrl and no proxy: key must not be written")
    has_env(base, "MAESTRO_REQUIRE_UI_AUTH", "true")
    s.toml_check('. == {"csp": "example-provider", "datacenter": "lint"}', text=base)
    s.render('{"auth":{"dex":{"issuerUrl":"https://idp.example.com/dex"}}}')
    has_env(s.out, "MAESTRO_DEX_ISSUER_URL", "https://idp.example.com/dex")
    has_env(s.out, "MAESTRO_AUTH_REDIRECT_URL", "https://remediation-orchestrator.example.com/auth/callback")
    s.render('{"publicUrl":"https://remediation-orchestrator.example.com:8443/"}')
    has_env(s.out, "MAESTRO_HOST", "remediation-orchestrator.example.com:8443")
    has_env(s.out, "MAESTRO_AUTH_REDIRECT_URL", "https://remediation-orchestrator.example.com:8443/auth/callback")
    s.render('{"database":{"poolMaxConnections":25},"environmentId":"blue"}')
    has_env(s.out, "MAESTRO_DB_POOL_MAX_CONNECTIONS", "25")
    has_env(s.out, "MAESTRO_ENVIRONMENT_ID", "blue")
    s.render('{"database":{"poolMaxConnections":0}}')
    lacks(s.out, "MAESTRO_DB_POOL_MAX_CONNECTIONS")

    # Startup migrations stay off by default, because the bootstrap chart migrates. With
    # database.migrateOnStartup the binary migrates at startup, and only that variable changes.
    has_env(base, "MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS", "true")
    s.render('{"database":{"migrateOnStartup":false}}')
    check.true(s.out == base, "database.migrateOnStartup: false must render like the default")
    s.render('{"database":{"migrateOnStartup":true}}')
    has_env(s.out, "MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS", "false")
    check.eq(
        s.out.replace(
            env_line("MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS", "false"),
            env_line("MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS", "true"),
        ),
        base,
    )
    s.neg(
        '{"extraEnv":[{"name":"MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS","value":"false"}]}',
        "MAESTRO_ prefix is reserved",
    )

    # A null or string value must not decide whether NRO migrates: the schema requires a boolean
    # (the string "false" would otherwise be truthy and turn startup migrations on).
    s.neg('{"database":{"migrateOnStartup":null}}', "at '/database': missing property 'migrateOnStartup'")
    s.neg('{"database":{"migrateOnStartup":"true"}}', "at '/database/migrateOnStartup': got string, want boolean")
    s.neg('{"database":{"migrateOnStartup":"false"}}', "at '/database/migrateOnStartup': got string, want boolean")
    lacks(base, "MAESTRO_OPEN_TELEMETRY_METRICS_DESTINATION")
    has(base, "revisionHistoryLimit: 3")
    s.render('{"deploymentStrategy":{"type":"RollingUpdate"}}')
    has(s.out, "type: RollingUpdate")

    # An empty override merges with the chart default and keeps Recreate.
    s.render('{"deploymentStrategy":{}}')
    has(s.out, "strategy:\n    type: Recreate")

    # Both security contexts accept additional fields and a Localhost seccomp profile.
    s.render(
        '{"securityContext":{"runAsNonRoot":true,"capabilities":{"add":["NET_BIND_SERVICE"]}},"podSecurityContext":{"seccompProfile":{"type":"Localhost","localhostProfile":"profiles/nro.json"},"supplementalGroups":[2000]}}'
    )
    has(s.out, "localhostProfile: profiles/nro.json")
    has(s.out, "NET_BIND_SERVICE")
    has(s.out, "readOnlyRootFilesystem: true")
    s.render(
        '{"development":{"allowInsecureHttp":true},"publicUrl":"http://localhost:6787","auth":{"dex":{"issuerUrl":"http://127.0.0.1:5556/dex"}}}'
    )
    s.render('{"development":{"allowInsecureHttp":true},"publicUrl":"http://localhost:6787"}')
    check.true(s.negatives >= 4, "negative coverage dropped")
