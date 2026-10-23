# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check the production-like chart render with the nginx Temporal UI proxy.

The chart suite covers proxy routing and authorization subrequests alongside the
optional resources and shared metadata rendered with that configuration.
It also checks Temporal UI links and rejects unsupported proxy overrides.
"""

from nrotest.chart import (
    BASE,
    PROD,
    ROUTE,
    ROUTE_API,
    SECURE,
    SM_API,
    ChartTest,
    has_kind,
    kind_count,
    lacks_kind,
    query,
)
from nrotest.helpers import check, has, write_text


def test_production_like_ingress_proxy_monitor_pdb():
    s = ChartTest()
    prod = s.render(files=PROD)
    lacks_kind(prod, "HTTPRoute")
    for kind in ["Ingress", "ServiceMonitor", "PodDisruptionBudget", "NetworkPolicy"]:
        has_kind(prod, kind)
    check.true(
        kind_count(prod, "NetworkPolicy") == 3, "NVIDIA Remediation Orchestrator, nginx and temporal-web policies"
    )
    check.true(
        kind_count(prod, "Deployment") == 2 and kind_count(prod, "Service") == 2,
        "two Deployments and two Services",
    )

    # Conflicting custom labels must not break NVIDIA Remediation Orchestrator or nginx selectors. Other labels
    # still reach both workloads, and podLabels override commonLabels on NVIDIA Remediation Orchestrator.
    s.render(
        '{"commonLabels":{"app.kubernetes.io/name":"wrong","app.kubernetes.io/instance":"wrong","app.kubernetes.io/component":"wrong","app.kubernetes.io/managed-by":"wrong","helm.sh/chart":"wrong","team":"operations","layer":"common"},"podLabels":{"app.kubernetes.io/name":"also-wrong","app.kubernetes.io/instance":"also-wrong","app.kubernetes.io/component":"also-wrong","layer":"pod"}}',
        files=PROD,
    )
    chart_label = query(["yq", "-r", '.name + "-" + .version', (s.chart + "/Chart.yaml")])
    s.jq_check(
        """
  [.[] | select(.kind == "Deployment")] as $deployments
  | ($deployments | length == 2) and all($deployments[];
      .spec.selector.matchLabels as $selector
      | .spec.template.metadata.labels as $pod
      | .metadata.labels as $resource
      | all($selector | to_entries[]; $pod[.key] == .value and $resource[.key] == .value)
        and $pod.team == "operations"
        and $resource["app.kubernetes.io/managed-by"] == "Helm"
        and $resource["helm.sh/chart"] == $chart
        and $pod.layer == (if $selector["app.kubernetes.io/component"] == "nginx" then "common" else "pod" end))
""",
        "custom labels changed selectors or discarded unrelated labels",
        args=["--arg", "chart", chart_label],
    )

    # commonAnnotations reaches every rendered resource, the optional ones included, and the test
    # Pod keeps its chart-owned hook annotations over a conflicting key.
    ANNOTATED = '{"commonAnnotations":{"example.com/owner":"ops","helm.sh/hook-delete-policy":"hook-failed"},"kubernetesAccess":{"enabled":true,"rules":[{"apiGroups":[""],"resources":["pods"],"verbs":["get"]}]}}'
    for files in [ROUTE, PROD]:
        s.render(ANNOTATED, files=files)
        s.jq_check(
            """
	  all(.[]; .metadata.annotations["example.com/owner"] == "ops")
	  and ([.[] | select(.kind == "Pod") | .metadata.annotations]
	       == [{"example.com/owner": "ops", "helm.sh/hook": "test", "helm.sh/hook-delete-policy": "before-hook-creation,hook-succeeded"}])
	""",
            "commonAnnotations must reach every resource of " + files + " without replacing the test hook annotations",
        )
        if files == ROUTE:
            has_kind(s.out, "HTTPRoute")

    # The last, production-like render covers every other optional kind, all three policies included.
    s.jq_check(
        """
  (map(.kind) | unique) as $kinds
  | all(["ConfigMap", "Deployment", "Ingress", "NetworkPolicy", "Pod", "PodDisruptionBudget", "Role", "RoleBinding",
         "Service", "ServiceAccount", "ServiceMonitor"][]; IN($kinds[]))
  and ([.[] | select(.kind == "NetworkPolicy")] | length) == 3
""",
        "the commonAnnotations render must cover every optional resource kind",
    )

    # YAML-sensitive identities stay strings in metadata, selectors, pod labels and
    # references. A numeric nameOverride gets a safe Service fullname prefix.
    for identity in ["on", "true", "null", "1234"]:
        fullname = identity
        if identity == "1234":
            fullname = "nro-1234"
        write_text(
            (s.tmp + "/string-identities.json"),
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "identity",
                    identity,
                    "--arg",
                    "fullname",
                    fullname,
                    """{
    nameOverride: $identity, fullnameOverride: $fullname,
    serviceAccount: {name: $identity}, temporal: {uiProxy: {enabled: false}},
    kubernetesAccess: {enabled: true, rules: [{apiGroups: [""], resources: ["pods"], verbs: ["get"]}]}
  }""",
                ]
            ),
        )
        s.helm(
            "template",
            identity,
            s.chart,
            "--namespace",
            identity,
            "-f",
            s.chart + "/" + BASE,
            "-f",
            s.chart + "/ci/lint-production-like.yaml",
            "-f",
            s.tmp + "/string-identities.json",
            "--api-versions",
            SM_API,
        )
        s.jq_check(
            """
    map(select(.kind != null))
    | [.[] | .. | objects | select(has("app.kubernetes.io/name")) | .["app.kubernetes.io/name"]] as $names
    | [.[] | .. | objects | select(has("app.kubernetes.io/instance")) | .["app.kubernetes.io/instance"]] as $instances
    | ($names | length > 0) and all($names[]; . == $identity)
      and ($instances | length > 0) and all($instances[]; . == $identity)
      and all(.[]; .metadata.name | type == "string")
      and (.[] | select(.kind == "Service")).metadata.name == $fullname
      and (.[] | select(.kind == "Deployment")).spec.template.spec.serviceAccountName == $identity
      and (.[] | select(.kind == "ServiceAccount")).metadata.name == $identity
      and (.[] | select(.kind == "RoleBinding")).subjects == [{kind: "ServiceAccount", name: $identity, namespace: $identity}]
      and (.[] | select(.kind == "ServiceMonitor")).metadata.namespace == $identity
      and (.[] | select(.kind == "ServiceMonitor")).spec.namespaceSelector.matchNames == [$identity]
      and all((.[] | select(.kind == "Ingress")).spec.rules[].http.paths[]; .backend.service.name == $fullname)
  """,
            "YAML-sensitive identity " + identity + " changed type or broke a resource reference",
            args=["--arg", "identity", identity, "--arg", "fullname", fullname],
        )
        for line in s.out.splitlines():
            check.false(
                any([line.strip() == key + ": " + identity for key in ["name", "namespace", "serviceAccountName"]]),
                "YAML-sensitive identity must be quoted",
            )

    # Service names require an alphabetic start even though Helm release names may
    # begin with digits. fullnameOverride lets those releases use a valid name.
    for release in ["9demo", "9remediation-orchestrator"]:
        s.helm(
            "template",
            release,
            s.chart,
            "-f",
            s.chart + "/" + BASE,
            error="must start with a lowercase letter to be a valid Kubernetes Service name",
        )
        s.helm("template", release, s.chart, "-f", s.chart + "/" + BASE, "--set-string", "fullnameOverride=nro-9demo")
        s.jq_check(
            '\n    .[] | select(.kind == "Service") | .metadata.name == "nro-9demo"\n  ',
            "a numeric release name with a valid fullnameOverride must work",
        )

    # HTTPRoute has its own backend reference path; exercise an unsuffixed name.
    s.helm(
        "template",
        "true",
        s.chart,
        "--namespace",
        "true",
        "-f",
        s.chart + "/" + BASE,
        "-f",
        s.chart + "/ci/lint-httproute.yaml",
        "--set-string",
        "fullnameOverride=true",
        "--api-versions",
        ROUTE_API,
    )
    s.jq_check(
        """
  (.[] | select(.kind == "HTTPRoute")) as $route
  | $route.metadata.name == "true" and $route.spec.rules[0].backendRefs[0].name == "true"
""",
        "HTTPRoute identity and backend name must remain strings",
    )
    ingress = prod.split("kind: Ingress", 1)[-1]
    ingress = ingress.split("\n---", 1)[0]
    has(ingress, 'name: "custom-remediation-orchestrator-nginx"', "ingress must route to the proxy")
    has(ingress, "number: 80", "ingress must route to the proxy")
    has(ingress, '- host: "remediation-orchestrator.example.com"')
    has(ingress, '- host: "remediation-orchestrator.internal.example.com"')
    has(
        prod,
        'temporal_ui_base_url = "https://remediation-orchestrator.example.com/temporal/namespaces/remediation-orchestrator/"',
    )
    has(
        prod, '[[environments]]\n    name = "staging"\n    url = "https://remediation-orchestrator-staging.example.com"'
    )
    has(prod, 'color = "#3b82f6"')
    has(prod, 'description = "Pre-production"')
    s.toml_check('.csp == "example-provider" and .datacenter == "lint"', text=prod)
    s.toml_check(
        '.temporal_ui_base_url == "https://remediation-orchestrator.example.com/temporal/namespaces/remediation-orchestrator/"',
        text=prod,
    )
    s.toml_check(
        '.environments == [{"name": "staging", "url": "https://remediation-orchestrator-staging.example.com", "color": "#3b82f6", "description": "Pre-production"}]',
        text=prod,
    )

    # relatedEnvironments entries that need escaping must round-trip through the generated TOML
    envs = query(
        [
            "jq",
            "-cn",
            """[{name: "Staging \\"one\\"", url: "https://staging.example.com/", color: "#3b82f6",
                 description: "He said \\"hi\\" at C:\\\\ops <b> & more"},
                {name: "Production", url: "https://production.example.com"}]""",
        ]
    )
    escaped = s.render('{"relatedEnvironments":' + envs + "}", files=PROD)
    has(
        escaped,
        'description = "He said \\"hi\\" at C:\\\\ops \\u003cb\\u003e \\u0026 more"',
        "description must be escaped",
    )
    s.toml_check(".environments == " + envs, text=escaped)
    s.toml_check('.csp == "example-provider" and .datacenter == "lint"', text=escaped)
    has(prod, "proxy_pass http://custom-remediation-orchestrator:6787/internal/authz/temporal;")
    has(prod, "proxy_pass http://temporal-web:8080;")
    has(prod, 'image: "nginxinc/nginx-unprivileged:1.27.5"')

    # Service and destination pod ports can differ. Policy ports also support
    # named container ports, including names that are YAML boolean-like strings.
    for pod_port in ["8080", "9090", '"http"', '"on"', '"8080-web"']:
        s.render(
            query(
                [
                    "jq",
                    "-cn",
                    "--argjson",
                    "port",
                    pod_port,
                    "{temporal: {ui: {port: 80}, uiProxy: {networkPolicy: {webPodPort: $port}}}}",
                ]
            ),
            files=PROD,
        )
        has(s.out, "proxy_pass http://temporal-web:80;", "nginx must connect to the Service port")
        s.jq_check(
            """
    .[] | select(.kind == "NetworkPolicy" and .metadata.name == "custom-remediation-orchestrator-temporal-web")
    | .spec.ingress[0].ports == [{protocol: "TCP", port: $port}]
  """,
            "Temporal UI NetworkPolicy did not preserve destination pod port " + pod_port,
            args=["--argjson", "port", pod_port],
        )
    s.render('{"temporal":{"ui":{"port":80}}}', files=PROD)
    s.jq_check(
        """
  .[] | select(.kind == "NetworkPolicy" and .metadata.name == "custom-remediation-orchestrator-temporal-web")
  | .spec.ingress[0].ports[0].port == 8080
""",
        "changing the Temporal UI Service port must preserve the default pod port",
    )

    # Each proxied location must carry its own forwarding headers. A server-level
    # occurrence cannot satisfy this check because nginx would not inherit it.
    nginx = query(
        ["yq", "-r", 'select(.kind == "ConfigMap" and .data."nginx.conf" != null) | .data."nginx.conf"'], prod
    )
    for location in ["location / {", "location /temporal/ {", "location = /_remediation_orchestrator_temporal_authz {"]:
        block = nginx.split(location, 1)[1].split("    }", 1)[0]
        for header in [
            "Host $http_host",
            "X-Real-IP $remote_addr",
            "X-Forwarded-For $proxy_add_x_forwarded_for",
            "X-Forwarded-Proto $scheme",
            "X-Forwarded-Host $http_host",
        ]:
            has(block, ("proxy_set_header " + header + ";"), (location + " is missing " + header))

    # /temporal without a slash gets a relative redirect that keeps the query. absolute_redirect
    # sits at server level (four spaces), so no nginx redirect names the internal http listener
    # on port 8080 behind TLS termination.
    has(nginx, "\n    absolute_redirect off;\n", "nginx must generate relative redirects")
    has(
        nginx,
        "    location = /temporal {\n      return 301 /temporal/$is_args$args;\n    }",
        "/temporal must redirect relatively to /temporal/",
    )
    has(prod, "path: /metrics")
    has(prod, "app.kubernetes.io/component: web")
    s.render(
        '{"temporal":{"uiUrl":"https://ui.example.com/temporal/namespaces/remediation-orchestrator/"}}', files=PROD
    )
    has(
        s.out,
        'temporal_ui_base_url = "https://ui.example.com/temporal/namespaces/remediation-orchestrator/"',
        "explicit uiUrl wins over the derived one",
    )

    # NRO appends workflows/<id>/<run>/history directly, so an explicit uiUrl must end with the
    # decoded namespace path and a slash. The suffix is literal text, not a pattern.
    s.render('{"temporal":{"namespace":"nro.prod","uiUrl":"http://localhost:8080/namespaces/nro.prod/"}}')
    s.toml_check('.temporal_ui_base_url == "http://localhost:8080/namespaces/nro.prod/"')
    for url in [
        "https://temporal.example.org/namespaces/remediation%2Dorchestrator/",
        "https://temporal.example.org/temporal/namespaces/remediation%2dorchestrator/",
    ]:
        s.render('{"temporal":{"uiUrl":"' + url + '"}}')
        s.toml_check('.temporal_ui_base_url == "' + url + '"')
    for url in [
        "https://temporal.example.org",
        "https://temporal.example.org/",
        "https://temporal.example.org/namespaces/remediation-orchestrator",
        "https://temporal.example.org/namespaces/default/",
        "https://temporal.example.org/namespaces/remediation%2Ddefault/",
        "https://temporal.example.org/namespaces/remediation-orchestrator/workflows/",
    ]:
        s.neg(
            '{"temporal":{"uiUrl":"' + url + '"}}',
            'temporal.uiUrl path must end with /namespaces/remediation-orchestrator/ (got "'
            + url
            + '"): NVIDIA Remediation Orchestrator appends workflows/<workflow ID>/<run ID>/history to it',
        )
    s.neg(
        '{"temporal":{"namespace":"nro.prod","uiUrl":"https://temporal.example.org/namespaces/nroxprod/"}}',
        "temporal.uiUrl path must end with /namespaces/nro.prod/",
    )

    # Query/fragment contents cannot stand in for a path. Even empty delimiters would
    # receive the appended workflow path instead of extending the URL's path.
    for url in [
        "https://temporal.example.org/?target=/namespaces/remediation-orchestrator/",
        "https://temporal.example.org/#/namespaces/remediation-orchestrator/",
        "https://temporal.example.org/namespaces/remediation-orchestrator/?view=workflows",
        "https://temporal.example.org/namespaces/remediation-orchestrator/#workflows",
        "https://temporal.example.org/namespaces/remediation-orchestrator/?",
        "https://temporal.example.org/namespaces/remediation-orchestrator/#",
        "https:///namespaces/remediation-orchestrator/",
    ]:
        s.neg(
            '{"temporal":{"uiUrl":"' + url + '"}}',
            "temporal.uiUrl must be an absolute http(s) URL with a host and no query or fragment",
        )

    # The proxy always blocks /internal/ and /metrics; the former switches are gone.
    s.neg(
        '{"temporal":{"uiProxy":{"blockInternalPaths":false}}}',
        "at '/temporal/uiProxy': additional properties 'blockInternalPaths' not allowed",
        files=PROD,
    )
    s.neg(
        '{"temporal":{"uiProxy":{"clientMaxBodySize":"5m"}}}',
        "at '/temporal/uiProxy': additional properties 'clientMaxBodySize' not allowed",
        files=PROD,
    )

    # The free-form nginx extraConfig was removed: it could bypass the /temporal/ authorization.
    s.neg(
        '{"temporal":{"uiProxy":{"extraConfig":"add_header X-Test 1;"}}}',
        "at '/temporal/uiProxy': additional properties 'extraConfig' not allowed",
        files=PROD,
    )

    # without networkPolicy no policies are rendered, even with the proxy
    s.render('{"networkPolicy":{"enabled":false}}', files=PROD)
    lacks_kind(s.out, "NetworkPolicy")

    # ServiceMonitor options
    s.render(
        '{"metrics":{"serviceMonitor":{"enabled":true,"namespace":"monitoring","labels":{"release":"prom"},"interval":"15s"}}}'
    )
    has(s.out, 'namespace: "monitoring"')
    has(s.out, "release: prom")
    has(s.out, "interval: 15s")
    s.render(files=SECURE, api=SM_API)
    check.true(s.negatives >= 17, "negative coverage dropped")
