# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run Helmfile state, identity and authentication regression checks for validate.py.

Using a shared Stack, these checks prepare local/dev render evidence, exercise
state-file paths, kube-context selection and a declared custom environment, and verify
value ownership and UI wiring.
This module executes the declarative rejection catalogs and checks their
diagnostics, keeping test orchestration separate from the fixture matrices.
"""

import json
import os
import shutil
import sys
import tempfile

from nrotest.cache import seed_helm_cache
from nrotest.cases_common import NRO_TEMPLATE, RENDER
from nrotest.cases_passthrough import PASSTHROUGH_REJECTIONS, REJECT_BUILD_AND_LIST_CASES
from nrotest.cases_services import BOOTSTRAP_REJECTIONS, SERVICE_REJECTIONS
from nrotest.cases_state import (
    AUTH_CHART_KEY_VALUES,
    AUTH_TELEPORT_APP_NAME_VALUES,
    INJECTION_CASES,
    REJECT_OVERLAYS,
    REJECT_STATES,
    STATE_REJECTIONS,
)
from nrotest.helpers import command, read_text, write_text
from nrotest.validation_helpers import ensure


def check_base(stack):
    example = read_text(stack.root + "/helmfile/state-values/dev.example.yaml")
    replacements = {
        "REPLACE_ME_NAMESPACE": "remediation-orchestrator-dev",
        "REPLACE_ME_STORAGE_CLASS": '""',
        "REPLACE_ME_PUBLIC_URL": "https://remediation-orchestrator.example.org",
        "REPLACE_ME_IMAGE_REPOSITORY": "registry.example.org/team/remediation-orchestrator",
    }
    dev = example
    for placeholder, value in replacements.items():
        ensure(placeholder in example, "example no longer supplies " + placeholder)
        dev = dev.replace(placeholder, value)
    ensure(
        not any("REPLACE_ME" in line for line in dev.splitlines() if not line.lstrip().startswith("#")),
        "unreplaced example placeholder",
    )
    stack.dev = stack.write("dev-example.yaml", dev)

    # Check the identity helpers stay usable by Helmfile's tpl implementation.
    identity = read_text(stack.root + "/charts/remediation-orchestrator/templates/_identity.tpl")
    definitions = [line for line in identity.splitlines() if line.startswith("{{- define ")]
    ensure(
        definitions
        == [
            '{{- define "remediation-orchestrator.%s" -}}' % name
            for name in ["name", "fullname", "componentSelectorLabels", "selectorLabels"]
        ],
        "identity template must define exactly four shared identity helpers",
    )
    ensure(
        not any(
            term in identity
            for term in ["lookup", "toToml", "mustToToml", "required", ".Capabilities", ".Files", "tpl "]
        ),
        "identity template uses Helm-only functions or objects",
    )
    state = stack.state(
        stack.helmfile(
            ["-e", "local", "build"], stdout="repositories.state.yaml", stderr="repositories.state.log"
        ).stdout
    )
    pinned = {chart["chart"].split("/")[0]: chart["repository"] for chart in stack.lock["charts"]}
    repositories = state["repositories"]
    ensure(
        len(repositories) == len(pinned)
        and all(
            repo["url"].startswith("https://") and pinned.get(repo["name"]) == repo["url"] for repo in repositories
        ),
        "every Helmfile repository must match the HTTPS lock entry",
    )
    seed_helm_cache(stack.lock, os.getenv("NRO_UPSTREAM_CHARTS"), stack.env)
    for environment in ["local", "dev"]:
        args = stack.env_args(environment)
        stack.helmfile(args + ["build"], stdout=environment + ".state.yaml", stderr=environment + ".build.log")
        stack.helmfile(args + ["show-dag"], stdout=environment + ".dag.txt", stderr=environment + ".dag.log")
        stack.helmfile(args + RENDER, stdout=environment + ".manifests.yaml", stderr=environment + ".render.log")
    missing_state = stack.helmfile(
        ["-e", "dev", "build"], stdout="missing-state-file-dev.stdout", stderr="missing-state-file-dev.log", good=False
    )
    ensure(missing_state.returncode != 0, "dev accepted no state file")
    missing_environment = stack.helmfile(
        ["build"], stdout="missing-environment.stdout", stderr="missing-environment.log", good=False
    )
    ensure(missing_environment.returncode != 0, "build accepted no environment")
    sys.stdout.write("Helmfile local/dev build, DAG, render and identity checks passed\n")


def check_state_paths(stack):
    # Native operators select the Helmfile directory and keep state files anywhere. Absolute
    # paths work from any directory; a relative path resolves from helmfile/, never from the
    # caller. Each form builds the explicit-file state above and renders the same NRO manifests.
    root = stack.root
    external = stack.path("external state")
    os.makedirs(external, exist_ok=True)
    shutil.copyfile(stack.dev, external + "/dev state.yaml")
    built = stack.evidence("dev.state.yaml")
    baseline = stack.helmfile(
        stack.env_args("dev") + NRO_TEMPLATE, stdout="path-baseline.yaml", stderr="path-baseline.log"
    ).stdout

    def native(name, cwd, args, good=True):
        # Direct argv with an explicit cwd: Stack.helmfile always selects the definition file
        # from the module root, so it cannot exercise directory-form -f or caller cwd.
        result = command(["helmfile"] + args, env=stack.env, cwd=cwd)
        write_text(stack.path("path-" + name + ".yaml"), result.stdout)
        write_text(stack.path("path-" + name + ".log"), result.stderr)
        if good:
            ensure(
                result.returncode == 0,
                "%s: helmfile %r failed in %s; evidence in %s\n%s" % (name, args, cwd, stack.dir, result.stderr),
            )
        return result

    # A new directory, so no existing local state file is overwritten or removed.
    in_tree = tempfile.mkdtemp(prefix="path-forms.", dir=root + "/helmfile/state-values")
    try:
        shutil.copyfile(stack.dev, in_tree + "/dev.local.yaml")
        for name, cwd, selection in [
            [
                "root-external",
                root,
                ["-f", "./helmfile", "-e", "dev", "--state-values-file", external + "/dev state.yaml"],
            ],
            [
                "root-in-tree",
                root,
                [
                    "-f",
                    "./helmfile",
                    "-e",
                    "dev",
                    "--state-values-file",
                    "state-values/" + os.path.basename(in_tree) + "/dev.local.yaml",
                ],
            ],
            [
                "unrelated-cwd",
                stack.dir,
                ["-f", root + "/helmfile", "-e", "dev", "--state-values-file", external + "/dev state.yaml"],
            ],
            [
                "caller-anchored",
                external,
                [
                    "-f",
                    root + "/helmfile",
                    "-e",
                    "dev",
                    "--state-values-file",
                    os.path.join(external, "dev state.yaml"),
                ],
            ],
        ]:
            ensure(
                native(name + ".state", cwd, selection + ["build"]).stdout == built, name + " built a different state"
            )
            ensure(
                native(name, cwd, selection + NRO_TEMPLATE).stdout == baseline,
                name + " rendered different NRO manifests",
            )
    finally:
        shutil.rmtree(in_tree, ignore_errors=True)

    # A missing file, a file relative to the caller and the module-root form of an in-tree file
    # fail because Helmfile finds no file under helmfile/.
    missing = "environment values file matching"
    for name, cwd, path in [
        ["missing", stack.dir, external + "/absent.yaml"],
        ["caller", external, "dev state.yaml"],
        ["root", root, "helmfile/state-values/dev.example.yaml"],
    ]:
        helmfile = "./helmfile" if cwd == root else root + "/helmfile"
        result = native(name, cwd, ["-f", helmfile, "-e", "dev", "--state-values-file", path, "build"], good=False)
        output = result.stdout + result.stderr
        ensure(
            result.returncode != 0 and '%s "%s" does not exist' % (missing, path) in output,
            "path-%s: expected a missing state file; evidence in %s\n%s" % (name, stack.dir, output),
        )

    # Repeated external files apply in command order, so the later one wins.
    write_text(external + "/ns first.yaml", "namespace: path-first\n")
    write_text(external + "/ns second.yaml", "namespace: path-second\n")
    for first, later in [["first", "second"], ["second", "first"]]:
        result = native(
            "order-" + first + "-" + later + ".state",
            root,
            ["-f", "./helmfile", "-e", "dev"]
            + ["--state-values-file", external + "/dev state.yaml"]
            + ["--state-values-file", external + "/ns " + first + ".yaml"]
            + ["--state-values-file", external + "/ns " + later + ".yaml", "build"],
        )
        actual = stack.releases(result.stdout)["remediation-orchestrator"]["namespace"]
        ensure(
            actual == "path-" + later,
            "state files ordered %s %s set namespace %s, expected path-%s" % (first, later, actual, later),
        )
    sys.stdout.write("Helmfile native state path checks passed\n")


def check_context(stack):
    log = stack.path("context-helm.jsonl")
    # A pass-through to the real Helm that logs each argv, so the test can see
    # which kube context Helmfile handed to Helm.
    wrapper_source = (
        "#!/usr/bin/env python3\n"
        "import json, subprocess, sys\n"
        'with open(%r, "a") as log:\n'
        '    log.write(json.dumps(sys.argv[1:]) + "\\n")\n'
        "sys.exit(subprocess.call([%r] + sys.argv[1:]))\n"
    ) % (log, shutil.which("helm"))
    wrapper = stack.write("context helm", wrapper_source)
    os.chmod(wrapper, 0o755)
    # The last case renders nro-temporal, the pinned Temporal chart Helm renders natively, with
    # a context holding a space and a slash.
    for expected, args in [
        ["kind-remediation-orchestrator", ["-e", "local", *NRO_TEMPLATE]],
        ["other-cluster", ["--kube-context", "other-cluster", "-e", "local", *NRO_TEMPLATE]],
        ["", stack.env_args("dev") + NRO_TEMPLATE],
        [
            "target cluster/review",
            ["--kube-context", "target cluster/review", "-e", "local", "-l", "name=nro-temporal", *RENDER],
        ],
    ]:
        write_text(log, "")
        stack.helmfile(["--helm-binary", wrapper] + args, stdout="context.yaml", stderr="context.log")
        actual = []
        for line in read_text(log).splitlines():
            argv = json.loads(line)
            if "template" in argv:
                actual.append(argv[argv.index("--kube-context") + 1] if "--kube-context" in argv else "")
        ensure(actual == [expected], "Helmfile kube context %r did not match %r" % (actual, expected))


def check_custom_environment(stack):
    # An operator adds a named environment by declaring it in helmfile.yaml.gotmpl next to
    # local and dev; a values file alone registers nothing. A copy of the Helmfile directory
    # declares staging, so the source tree is never edited. Every name other than local keeps
    # the shared-cluster checks.
    root = stack.path("custom-environment")
    shutil.copytree(stack.root + "/helmfile", root + "/helmfile")
    for sibling in ["charts", "scripts"]:
        os.symlink(stack.root + "/" + sibling, root + "/" + sibling)
    definition = root + "/helmfile/helmfile.yaml.gotmpl"
    dev = "      - environments/dev.yaml\n"
    source = read_text(definition)
    ensure(source.count(dev) == 1, "helmfile.yaml.gotmpl no longer declares dev as the copy expects")
    staging = "  staging:\n    values:\n      - environments/defaults.yaml\n" + dev
    staging += "      - environments/staging.yaml\n"
    write_text(definition, source.replace(dev, dev + staging))
    write_text(root + "/helmfile/environments/staging.yaml", "environmentId: staging\n")

    def build(name, args):
        result = command(["helmfile", "-f", "./helmfile"] + args + ["build"], env=stack.env, cwd=root)
        write_text(stack.path("custom-" + name + ".yaml"), result.stdout)
        write_text(stack.path("custom-" + name + ".log"), result.stderr)
        return result

    accepted = build("staging", ["-e", "staging", "--state-values-file", stack.dev])
    ensure(accepted.returncode == 0, "declared environment staging was rejected\n" + accepted.stderr)
    undeclared = build("undeclared", ["-e", "qa", "--state-values-file", stack.dev])
    ensure(undeclared.returncode != 0, "undeclared environment qa was accepted")
    for name, payload in [
        ["unauthenticated", {"auth": {"mode": "developmentNone"}, "development": {"allowUnauthenticated": True}}],
        ["allow-unauthenticated", {"development": {"allowUnauthenticated": True}}],
        ["insecure-http", {"development": {"allowInsecureHttp": True}}],
        [
            "spoofed-local-id",
            {
                "environmentId": "local",
                "auth": {"mode": "developmentNone"},
                "development": {"allowUnauthenticated": True},
            },
        ],
    ]:
        overlay = stack.write("custom-" + name + ".json", payload)
        result = build(name, ["-e", "staging", "--state-values-file", stack.dev, "--state-values-file", overlay])
        ensure(result.returncode != 0, "environment staging accepted the local-only setting " + name)
    sys.stdout.write("Helmfile custom environment checks passed\n")


def check_rejections(stack):
    # Run in the suite's case order: each case writes <name>.json and <name>.log evidence,
    # and the leak check below reads placeholder-nested.log.
    for name, expected, payload in (
        STATE_REJECTIONS + BOOTSTRAP_REJECTIONS + PASSTHROUGH_REJECTIONS + SERVICE_REJECTIONS
    ):
        stack.reject_overlay(name, expected, payload)
    ensure("do-not-echo" not in stack.evidence("placeholder-nested.log"), "placeholder diagnostic leaked its value")

    # The state files that REJECT_STATES rows name.
    dev = read_text(stack.dev)
    files = {
        "dev.example.yaml": stack.root + "/helmfile/state-values/dev.example.yaml",
        "storage-placeholder.yaml": stack.write(
            "storage-placeholder.yaml", dev.replace('storageClass: ""', "storageClass: REPLACE_ME_STORAGE_CLASS")
        ),
        "boolean-cnpg-install.yaml": stack.write("boolean-cnpg-install.yaml", 'cnpg:\n  install: "false"\n'),
        "shape-nan.yaml": stack.write("shape-nan.yaml", "postgresql:\n  values:\n    cluster:\n      foo: .nan\n"),
        "shape-inf.yaml": stack.write("shape-inf.yaml", "temporal:\n  replicas: -.inf\n"),
    }
    environments = {"local": ["-e", "local"], "dev": stack.env_args("dev"), "dev-alone": ["-e", "dev"]}
    for name, expected, environment, flag, value in REJECT_STATES:
        if flag == "--state-values-file":
            value = files[value]
        stack.reject(name, expected, environments[environment] + [flag, value, "build"])

    for name, expected, payload, *command in REJECT_OVERLAYS:
        stack.reject_overlay(name, expected, payload, command)
    for name, payload in [
        ["auth-teleport-app-name", AUTH_TELEPORT_APP_NAME_VALUES],
        ["auth-chart-key", AUTH_CHART_KEY_VALUES],
    ]:
        stack.helmfile(
            stack.env_args("dev") + ["--state-values-file", stack.write(name + ".json", payload), "build"],
            stdout=name + ".state.yaml",
            stderr=name + ".state.log",
        )
    for operation in ["build", "list"]:
        for name, expected, payload in REJECT_BUILD_AND_LIST_CASES:
            stack.reject_overlay(name + "-" + operation, expected, payload, [operation])
    for name, key, payload in INJECTION_CASES:
        path = stack.write("inject-" + name + ".yaml", payload)
        output = stack.reject(
            "inject-" + name,
            "state: at '/%s': got string, want integer (helmfile/state.schema.json)" % key,
            stack.env_args("dev") + ["--state-values-file", path, "build"],
        )
        ensure(
            not any(value in output for value in ["some-prod-context", "recovery", "cannot unmarshal"]),
            "injection payload reached a template or YAML parser",
        )
    for environment in ["local", "dev"]:
        args = ["-e", environment, "--state-values-file", stack.dev, "--state-values-set"]
        stack.reject(
            "operator-namespace-empty-" + environment,
            'cnpg.operatorNamespace must be a lowercase DNS label of at most 63 characters (got "")',
            args + ["cnpg.operatorNamespace=", "build"],
        )
        stack.reject(
            "temporal-namespace-" + environment,
            "temporal.namespace is required",
            args + ["temporal.namespace=", "build"],
        )
    # The operator name reaches a deferred hook template and the chart's fullnameOverride.
    # Reject malformed names in both install modes, including Go template expressions.
    for install in [True, False]:
        for index, deployment in enumerate(
            ["", "Bad_Name", "-operator", "operator-", "operator/name", "operator.name", '{{"HOME"|env}}', "a" * 64],
            1,
        ):
            name = "operator-name-%s-%d" % (str(install).lower(), index)
            path = stack.write(name + ".json", {"cnpg": {"install": install, "operatorDeployment": deployment}})
            stack.reject(
                name,
                "cnpg.operatorDeployment must be a lowercase DNS label of at most 63 characters",
                ["-e", "local", "--state-values-file", path, "build"],
            )
    stack.helmfile(
        stack.env_args("dev")
        + [
            "--state-values-set",
            "readiness.timeoutSeconds=601",
            "--state-values-set",
            "bootstrap.readiness.timeoutSeconds=539",
            "build",
        ],
        stdout="deadlines.state.yaml",
        stderr="deadlines.state.log",
    )
    stack.helmfile(
        ["-e", "local", "--state-values-set", "storageClass=REPLACE_ME_STORAGE_CLASS", "build"],
        stdout="placeholder-local.state.yaml",
        stderr="placeholder-local.state.log",
    )
    for install in ["true", "false"]:
        state = stack.helmfile(
            ["-e", "local", "--state-values-set", "cnpg.install=" + install, "build"],
            stdout="boolean-cnpg-" + install + ".yaml",
            stderr="boolean-cnpg-" + install + ".log",
        ).stdout
        ensure(("cnpg" in stack.releases(state)) == (install == "true"), "cnpg.install did not select the release")
    sys.stdout.write("Helmfile schema, placeholders, injection, fail-closed and CLI cases passed\n")


def check_ownership(stack):
    manifest = stack.overlay(
        "identity-tuning",
        {
            "remediation-orchestrator": {
                "database": {"poolMaxConnections": 7},
                "temporal": {"uiUrl": "https://temporal.example.invalid/namespaces/remediation-orchestrator-dev/"},
            }
        },
        ["-l", "name=remediation-orchestrator", "-l", "name=nro-bootstrap"] + RENDER,
    ).stdout
    stack.nro_env_check(
        manifest,
        '.MAESTRO_DB_POOL_MAX_CONNECTIONS == "7" and .MAESTRO_TEMPORAL_NAMESPACE == $ns',
        "passthrough tuning or namespace wiring changed",
        ns=json.loads(stack.yq(".temporal.namespace", read_text(stack.dev))),
    )
    state = stack.overlay(
        "wired",
        {"temporal": {"web": True}, "imagePullSecrets": [{"name": "regcred"}]},
        ["-l", "name=remediation-orchestrator", "build", "--embed-values"],
    ).stdout
    values = stack.releases(state)["remediation-orchestrator"]["values"][0]
    tunables = ["fullnameOverride", "database.poolMaxConnections", "temporal.uiUrl", "temporal.ui.service"]
    leaves = json.loads(
        stack.run(
            ["jq", '[paths(type != "object") | select(all(.[]; type == "string")) | join(".")]'],
            stdin=json.dumps(values),
        ).stdout
    )
    ensure(all(key in leaves for key in tunables), "tunables no longer set by template")
    wired = [leaf for leaf in leaves if leaf not in tunables]
    ensure(bool(wired), "template rendered no wired values")
    payload = stack.run(
        [
            "jq",
            "--argjson",
            "tunables",
            json.dumps(tunables),
            '{"remediation-orchestrator": (reduce ($tunables[] | split(".")) as $path (.; delpaths([$path])))}',
        ],
        stdin=json.dumps(values),
    ).stdout
    output = stack.reject_overlay("owned-every-wired-value", "not under remediation-orchestrator", payload)
    # The validator may reject a wired leaf through any owned parent key, and
    # one parent rejection can cover several leaves. Accept a diagnostic for
    # any prefix of the leaf's path, not just the exact leaf.
    for leaf in wired:
        segments = leaf.split(".")
        ensure(
            any(
                "Set %s at the top level, not under remediation-orchestrator" % ".".join(segments[: i + 1]) in output
                for i in range(len(segments))
            ),
            "wired value accepted through passthrough: " + leaf,
        )
    local_state = stack.docs(stack.evidence("local.state.yaml"))
    ensure(
        [state["helmDefaults"]["timeout"] for state in local_state if "helmDefaults" in state] == [900],
        "local readiness timeout changed",
    )
    stack.manifest_check(
        stack.evidence("local.manifests.yaml"),
        '([.[] | select(.kind == "Cluster") | .spec.instances] == [1, 1]) and ([.[] | select(.kind == "Deployment" and .metadata.name == "nro-temporal-frontend") | .spec.replicas] == [1]) and ([.[] | select(.kind == "ConfigMap" and (.metadata.name | startswith("nro-temporal-config"))) | .data[] | select(test("numHistoryShards: 4"))] | length) >= 1',
        "integer scalars did not reach local render",
    )


def check_authentication(stack):
    for enabled in [True, False]:
        name = "ui-proxy-" + ("true" if enabled else "false")
        manifest = stack.overlay(
            name,
            {"temporal": {"web": True}, "remediation-orchestrator": {"temporal": {"uiProxy": {"enabled": enabled}}}},
            ["-l", "name=nro-temporal", "-l", "name=remediation-orchestrator"] + RENDER,
        ).stdout
        path = stack.run(
            [
                "yq",
                "-r",
                'select(.kind == "Deployment" and .metadata.name == "nro-temporal-web") | .spec.template.spec.containers[].env[] | select(.name == "TEMPORAL_UI_PUBLIC_PATH") | .value',
            ],
            stdin=manifest,
        ).stdout.rstrip("\n")
        ensure(path == ("/temporal" if enabled else ""), "Temporal UI public path incorrect")
        if enabled:
            ensure("proxy_pass http://nro-temporal-web:8080;" in manifest, "UI proxy does not target managed service")
    custom = stack.overlay(
        "ui-proxy-custom",
        {
            "temporal": {"web": True},
            "remediation-orchestrator": {
                "temporal": {"ui": {"service": "custom-temporal-web"}, "uiProxy": {"enabled": True}}
            },
        },
        NRO_TEMPLATE,
    ).stdout
    ensure("proxy_pass http://custom-temporal-web:8080;" in custom, "UI service override lost")
    dex_tokens = stack.overlay(
        "auth-dex-verified-nvproxy",
        {
            "auth": {
                "trustedJwtIssuers": [
                    {
                        "issuer": "https://idp.example.org",
                        "audience": "nro",
                        "jwksUrl": "https://idp.example.org/keys",
                    }
                ]
            }
        },
        NRO_TEMPLATE,
    ).stdout
    stack.nro_env_check(
        dex_tokens,
        '.MAESTRO_DISABLE_NVPROXY_AUTH == "false" and .MAESTRO_ENABLE_OIDC_AUTH == "false" and .MAESTRO_DEX_BACKEND_URL != "" and (.MAESTRO_TRUSTED_JWT_ISSUERS | fromjson | .[0].issuer) == "https://idp.example.org"',
        "Dex with verified NVProxy issuers lost an authentication path",
    )
    stack.manifest_check(
        dex_tokens,
        '.[] | select(.kind == "Deployment" and .metadata.name == "remediation-orchestrator") | .spec.template.spec.containers[0].env[] | select(.name == "MAESTRO_DEX_CLIENT_SECRET") | .valueFrom.secretKeyRef.name == "remediation-orchestrator-dex-client"',
        "Dex client Secret was lost when NVProxy was enabled",
    )
    queries = {
        "nvproxy": '.MAESTRO_DISABLE_NVPROXY_AUTH == "false" and .MAESTRO_REQUIRE_UI_AUTH == "true" and .MAESTRO_AUTHORIZATION_PROVIDER == "rbac" and .MAESTRO_DEX_ISSUER_URL == "" and .MAESTRO_DEX_BACKEND_URL == "" and .MAESTRO_SITE_ADMIN_GROUPS != "" and (.MAESTRO_TRUSTED_JWT_ISSUERS | fromjson | .[0].issuer) == "https://idp.example.org"',
        "teleport": '.MAESTRO_ENABLE_TELEPORT_AUTH == "true" and .MAESTRO_TELEPORT_ISSUER == "teleport.example.org" and (.MAESTRO_TELEPORT_AUDIENCE | endswith(".svc.cluster.local:6787")) and .MAESTRO_DISABLE_NVPROXY_AUTH == "true" and .MAESTRO_REQUIRE_UI_AUTH == "true" and .MAESTRO_TRUSTED_JWT_ISSUERS == null',
        "oidcProxy": '.MAESTRO_ENABLE_OIDC_AUTH == "true" and .MAESTRO_DISABLE_NVPROXY_AUTH == "false" and .MAESTRO_REQUIRE_UI_AUTH == "true" and .MAESTRO_AUTHORIZATION_PROVIDER == "rbac" and .MAESTRO_DEX_ISSUER_URL == "" and (.MAESTRO_TRUSTED_JWT_ISSUERS | fromjson | .[0].issuer) == "https://idp.example.org"',
    }
    for mode in ["nvproxy", "teleport", "oidcProxy"]:
        auth = {"mode": mode, "dex": {"backendUrl": "", "existingSecret": "", "grpcAddress": ""}}
        if mode == "teleport":
            auth["teleport"] = {"appName": "remediation-orchestrator", "issuer": "teleport.example.org"}
        else:
            auth["trustedJwtIssuers"] = [
                {"issuer": "https://idp.example.org", "audience": "nro", "jwksUrl": "https://idp.example.org/keys"}
            ]
        overlay = {
            "auth": auth,
            "remediation-orchestrator": {
                "networkPolicy": {
                    "enabled": True,
                    "ingressPeers": [{"podSelector": {"matchLabels": {"app.kubernetes.io/name": "edge"}}}],
                },
                "ingress": {"enabled": False},
                "httpRoute": {"enabled": False},
            },
        }
        stack.overlay("auth-" + mode + ".state", overlay, ["build"])
        manifest = stack.overlay("auth-" + mode, overlay, NRO_TEMPLATE).stdout
        stack.nro_env_check(manifest, queries[mode], "auth mode environment incorrect: " + mode)
        if mode == "teleport":
            stack.manifest_check(
                manifest,
                '.[] | select(.kind == "Service" and .metadata.name == "remediation-orchestrator") | .metadata.annotations["teleport.dev/name"] == "remediation-orchestrator"',
                "Teleport service annotation lost",
            )
    for name, auth, provider in [
        ["none", {"authorizationProvider": "none", "siteAdminGroups": []}, "none"],
        ["empty-admins", {"siteAdminGroups": [], "allowEmptySiteAdminGroups": True}, "rbac"],
    ]:
        manifest = stack.overlay("authz-" + name, {"auth": auth}, NRO_TEMPLATE).stdout
        stack.nro_env_check(
            manifest,
            '.MAESTRO_AUTHORIZATION_PROVIDER == $provider and .MAESTRO_SITE_ADMIN_GROUPS == ""',
            "authorization opt-in failed: " + name,
            provider=provider,
        )
    sys.stdout.write("Helmfile authentication, authorization and Temporal UI routing checks passed\n")
