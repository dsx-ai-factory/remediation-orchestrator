# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Provide real-Helm rendering and manifest assertions for bootstrap test cases.

The component case modules share chart paths, values fixtures and Job lookups
through these helpers so rendering and manifest parsing use one convention.
"""

from pathlib import Path
import json
import os
from nrotest.helpers import check, command, run, test_env


A64 = "a" * 64
B64 = "b" * 64
ADMIN_IMAGE = "temporalio/admin-tools@sha256:a9f84fb9a374b2374fe2e67c8efc0468ff3f1c66c8a0b14597ec86e349e62bca"
SCRIPT = "files/temporal-prerequisites.sh"
JQ_DEFS = """
def init($job; $name): [$job.spec.template.spec.initContainers // [] | .[] | select(.name == $name)] | first;
def envmap: .env | map({key: .name, value: .}) | from_entries;
"""


def root():
    return os.getenv("NRO_HELM_ROOT", str(Path(__file__).resolve().parents[3]))


def chart():
    return root() + "/charts/remediation-orchestrator-bootstrap"


def fixture(name):
    return chart() + "/tests/fixtures/" + name + ".yaml"


def script_text(chart_dir=None):
    return (Path(chart_dir or chart()) / SCRIPT).read_text()


def temporal_container(job):
    """Return the Temporal Job's only container, checking it is the only one."""
    containers = job["spec"]["template"]["spec"]["containers"]
    check.eq([container["name"] for container in containers], ["temporal"])
    return containers[0]


def envmap(container):
    return {entry["name"]: entry for entry in container["env"]}


def helm_args(args=(), release="bootstrap", chart_dir=None):
    values = chart() + "/ci/lint-values.yaml"
    return ["helm", "template", release, str(chart_dir or chart()), "--namespace", "test-ns", "-f", values, *args]


def render(args=(), release="bootstrap", chart_dir=None):
    env = test_env()
    output = run(helm_args(args, release, chart_dir), env).stdout
    return parse_manifests(output, env)


def parse_manifests(text, env):
    """Return the non-empty rendered documents as Python values.

    yq writes one compact JSON document per line. Split on "\\n" only:
    splitlines() would also break on Unicode line separators inside strings."""
    documents = run(["yq", "-o", "json", "-I0", "."], env, stdin=text).stdout
    manifests = []
    for line in documents.split("\n"):
        if not line.strip():
            continue
        document = json.loads(line)
        # Empty YAML documents, such as a template that renders nothing, are null.
        if document is not None:
            manifests.append(document)
    return manifests


def render_fail(args):
    result = command(helm_args(args), env=test_env())
    check.true(result.returncode != 0, "Invalid values unexpectedly rendered: " + str(args))
    return result.stderr


def by_component(docs):
    """Map each rendered Job to its app.kubernetes.io/component label."""
    return {doc["metadata"]["labels"]["app.kubernetes.io/component"]: doc for doc in docs if doc["kind"] == "Job"}


def jobs(args=()):
    return by_component(render(args))


def ok(desc, value, expression, args=()):
    result = command(["jq", "-e", *args, JQ_DEFS + expression], env=test_env(), stdin=json.dumps(value))
    check.eq(result.returncode, 0, desc + ": " + expression + "\n" + result.stderr)


def init(job, name):
    return next_named(job["spec"]["template"]["spec"].get("initContainers", []), name)


def next_named(items, name):
    for item in items:
        if item["name"] == name:
            return item
    return None
