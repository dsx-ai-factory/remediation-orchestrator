# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Provide isolated Helm chart fixtures and render assertions for repository tests.

ChartTest runs explicit Helm commands, checks expected failures and parses
rendered config.toml through a scratch Helm chart.
Shared manifest queries and fixture paths let chart suites test the plain-Helm
contract independently of Helmfile stack validation.
"""

import json
import os
from pathlib import Path
import shutil

from nrotest.helpers import check, command, fail, has, mkdir, run, temp_dir, test_env, write_text

LOCAL = "examples/local.yaml"
SECURE = "examples/secure.yaml"
BASE = "ci/lint-values.yaml"
PROD = BASE + " ci/lint-production-like.yaml"
ROUTE = BASE + " ci/lint-httproute.yaml"
SM_API = "monitoring.coreos.com/v1/ServiceMonitor"
ROUTE_API = "gateway.networking.k8s.io/v1/HTTPRoute"

_TOML_PROBE = """{{- $marker := "__toml_probe_marker__" -}}
{{- $value := fromToml (printf "%s = true\\n%s" $marker (.Values.doc | default "")) -}}
{{- if not (hasKey $value $marker) -}}{{- fail (printf "TOML parse error: %v" (get $value "Error")) -}}{{- end -}}
{{- $_ := unset $value $marker -}}
# __toml_ok__
# __toml_json__ {{ toJson $value }}
"""

_DEPLOYMENT_POD = (
    '(.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator")'
    " | .spec.template.spec) as $pod | $pod.containers[0] as $c | "
)
_NRO_POLICY = (
    '(.[] | select(.kind == "NetworkPolicy"'
    ' and .spec.podSelector.matchLabels["app.kubernetes.io/component"] == "remediation-orchestrator"))'
    " as $p | $p.spec.ingress as $in | "
)
_GATEWAY_PEERS = '[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"gateway-system"}}}]'
_NOTES_PROBE = """apiVersion: v1
kind: ConfigMap
metadata:
  name: notes-probe
data:
  notes: {{ include "remediation-orchestrator/templates/NOTES.txt" . | toJson }}
"""

chart_states = []


class ChartTest:
    """One test's scratch directory, isolated tool environment and last Helm result.

    File lists (`files=`) are space-separated paths relative to the chart; overrides are JSON strings.
    """

    def __init__(self):
        self.tmp = temp_dir(prefix="nro-chart-")
        mkdir(self.tmp + "/toml-probe/templates")
        write_text(self.tmp + "/toml-probe/Chart.yaml", "apiVersion: v2\nname: toml-probe\nversion: 0.0.0\n")
        write_text(self.tmp + "/toml-probe/templates/probe.yaml", _TOML_PROBE)
        root = os.getenv("NRO_HELM_ROOT", str(Path(__file__).resolve().parents[2]))
        self.chart = root + "/charts/remediation-orchestrator"
        self.env = test_env()
        self.out = ""
        self.result = None
        self.parsed_configs = 0
        self.negatives = 0
        chart_states.append(self)

    def cli(self, argv, stdin=""):
        """Run a non-jq/yq tool (such as helm) in this test's isolated environment."""
        return run(argv, self.env, stdin=stdin).stdout.rstrip("\n")

    def helm(self, *args, error=None):
        result = command(["helm", *args], env=self.env)
        self.result = result
        output = result.stdout + result.stderr
        if error is None:
            check.eq(result.returncode, 0, "\n" + output)
        else:
            check.ne(result.returncode, 0, "unexpected successful Helm invocation")
            has(output, error, "expected '" + error + "' in:\n" + output)
        self.out = result.stdout.rstrip("\n")

    def _values_args(self, files, overrides, name):
        args = []
        for path in files.split():
            args += ["-f", self.chart + "/" + path]
        write_text(self.tmp + "/" + name, overrides)
        return args + ["-f", self.tmp + "/" + name]

    def render(self, overrides="{}", *, files=BASE, api="all", error=None):
        args = ["template", "custom", self.chart, "--namespace", "custom-namespace"]
        args += self._values_args(files, overrides, "overrides.json")
        # api selects the optional CRD capabilities: "all", "none", or an
        # explicit space-separated group/version/Kind list.
        if api == "all":
            apis = [SM_API, ROUTE_API]
        elif api == "none":
            apis = []
        else:
            apis = api.split()
        for name in apis:
            args += ["--api-versions", name]
        self.helm(*args, error=error)
        if error is None:
            self.out = normalize(self.out)
            text = config_toml(self.out)
            if text:
                parsed = self.toml_json(text)
                check.true(isinstance(json.loads(parsed), dict), "config.toml did not parse to a table")
                self.parsed_configs += 1
        return self.out

    def neg(self, overrides, error, *, files=BASE, api="all"):
        self.negatives += 1
        self.render(overrides, files=files, api=api, error=error)

    def guard(self, overrides, message, *, files=BASE):
        """Expect exactly one template failure, carrying message."""
        self.neg(overrides, message, files=files)
        errors = [
            line.split("): ", 1)[1]
            for line in self.result.stderr.splitlines()
            if line.startswith("Error: execution error at (")
        ]
        check.eq(errors, [message], "expected exact template diagnostic")

    def notes(self, overrides="{}", *, files=BASE):
        """Render the chart's NOTES.txt text into self.out.

        `helm install --dry-run=client` contacts the cluster on some Helm versions, so a scratch
        copy of the chart adds a template that renders the real NOTES.txt into a ConfigMap and
        `helm template` selects only it. copytree copies files, never links, so the added
        template cannot reach the source chart.
        """
        chart = self.tmp + "/notes-chart"
        if not os.path.isdir(chart):
            shutil.copytree(self.chart, chart)
            write_text(chart + "/templates/notes-probe.yaml", _NOTES_PROBE)
        args = ["template", "custom", chart, "--namespace", "custom-namespace"]
        args += ["--show-only", "templates/notes-probe.yaml"]
        self.helm(*args, *self._values_args(files, overrides, "notes.json"))
        self.out = query(["yq", "-r", ".data.notes"], self.out)
        return self.out

    def toml_json(self, text, expect_failure=False):
        write_text(self.tmp + "/probe-doc.toml", text + "\n")
        result = command(
            [
                "helm",
                "template",
                "probe",
                self.tmp + "/toml-probe",
                "--set-file",
                "doc=" + self.tmp + "/probe-doc.toml",
            ],
            env=self.env,
        )
        if expect_failure:
            check.ne(result.returncode, 0, "TOML probe accepted invalid TOML")
            return ""
        check.eq(result.returncode, 0, "TOML probe rejected document:\n" + result.stderr)
        has(result.stdout, "# __toml_ok__")
        for line in result.stdout.splitlines():
            if line.startswith("# __toml_json__"):
                return line.removeprefix("# __toml_json__").lstrip(" ")
        fail("TOML probe omitted JSON marker")

    def toml_check(self, filter, *, text=None):
        """Assert jq filter over the parsed managed config.toml in text (default self.out)."""
        toml = config_toml(self.out if text is None else text)
        check.true(bool(toml), "managed config.toml was not rendered")
        query(["jq", "-e", filter], self.toml_json(toml))

    def jq_check(self, filter, message, *, text=None, args=()):
        """Assert jq filter over the non-null YAML documents in text (default self.out), slurped into one array."""
        documents = run(["yq", "-o", "json"], self.env, stdin=self.out if text is None else text).stdout
        result = command(["jq", "-se", *args, "map(select(. != null)) | " + filter], env=self.env, stdin=documents)
        check.eq(result.returncode, 0, message + "\n" + result.stderr)

    def deploy_jq(self, filter, message):
        """jq_check with $pod (the main pod spec) and $c (its first container) bound."""
        self.jq_check(_DEPLOYMENT_POD + filter, message)

    def policy_jq(self, filter, message):
        """jq_check with $p (the main NetworkPolicy), $in (its ingress) and $peers bound."""
        self.jq_check(_NRO_POLICY + filter, message, args=["--argjson", "peers", _GATEWAY_PEERS])


def normalize(text):
    return "\n".join([line.rstrip(" \t") for line in text.splitlines()]).rstrip("\n")


def config_toml(text):
    found = False
    lines = []
    for line in text.splitlines():
        if found:
            if line.startswith("    ") or not line:
                lines.append(line[4:])
            else:
                break
        elif line == "  config.toml: |":
            found = True
    return "\n".join(lines).rstrip("\n")


def env_line(name, value):
    return '- name: %s\n              value: "%s"' % (name, value)


def has_env(text, name, value):
    has(text, env_line(name, value), "env " + name + "=" + value + " missing")


def kinds(text):
    return [line[6:] for line in text.splitlines() if line.startswith("kind: ")]


def kind_count(text, kind):
    return kinds(text).count(kind)


def has_kind(text, kind):
    check.true(kind_count(text, kind) > 0, "kind " + kind + " missing")


def lacks_kind(text, kind):
    check.eq(kind_count(text, kind), 0, "kind " + kind + " unexpectedly rendered")


def query(argv, stdin=""):
    """Run a stateless jq/yq query; jq/yq need no isolated test environment or render state."""
    return run(argv, {"PATH": os.getenv("PATH"), "LC_ALL": "C"}, stdin=stdin).stdout.rstrip("\n")


def merge_json(a, b):
    # jq's recursive object merge is used here to preserve the fixture semantics.
    return query(["jq", "-cn", "--argjson", "a", a, "--argjson", "b", b, "$a * $b"])
