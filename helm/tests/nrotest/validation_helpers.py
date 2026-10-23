# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Provide the Stack command and evidence harness for Helmfile validation tests.

The validation runners use it to write state overlays, save command output,
assert rejections and query rendered manifests.
Keeping this machinery here lets the runners describe stack behavior without
duplicating subprocess and evidence-file handling.
"""

import json

from nrotest.cases_common import RENDER
from nrotest.helpers import command, fail, read_text, write_text

_NRO_ENV = '.[] | select(.kind == "Deployment" and .metadata.name == "remediation-orchestrator") | .spec.template.spec.containers[0].env | map({(.name): .value}) | add'


def ensure(condition, message):
    if not condition:
        fail(message)


class Stack:
    """One validation run of the Helmfile stack: its sources, evidence directory and tool environment."""

    def __init__(self, root, directory, env):
        self.root = root
        self.dir = directory
        self.env = env
        self.lock = json.loads(read_text(root + "/helmfile/locks/upstream.lock.json"))
        # check_base sets the dev state file that every later dev command uses.
        self.dev = None

    def path(self, name):
        return self.dir + "/" + name

    def evidence(self, name):
        return read_text(self.path(name))

    def write(self, name, value):
        path = self.path(name)
        write_text(path, value if isinstance(value, str) else json.dumps(value))
        return path

    def run(self, argv, stdin="", good=True):
        result = command(argv, env=self.env, cwd=self.root, stdin=stdin)
        if good and result.returncode != 0:
            fail(f"validation command failed; evidence in {self.dir}\n{result.stderr}")
        return result

    def helmfile(self, args, stdout=None, stderr=None, good=True):
        """Run Helmfile, saving its stdout and stderr to the named evidence files."""
        result = self.run(["helmfile", "-f", self.root + "/helmfile/helmfile.yaml.gotmpl"] + args, good=False)
        if stdout:
            write_text(self.path(stdout), result.stdout)
        if stderr:
            write_text(self.path(stderr), result.stderr)
        if good and result.returncode != 0:
            fail(f"Helmfile {stdout or stderr or 'command'} failed; evidence in {self.dir}\n{result.stderr}")
        return result

    def env_args(self, environment):
        if environment == "dev":
            return ["-e", "dev", "--state-values-file", self.dev]
        return ["-e", environment]

    def overlay(self, name, value, command=RENDER, environment="dev"):
        """Run command with value as an extra state file; evidence is name.json, name.yaml and name.log."""
        path = self.write(name + ".json", value)
        return self.helmfile(
            self.env_args(environment) + ["--state-values-file", path, *command],
            stdout=name + ".yaml",
            stderr=name + ".log",
        )

    def build_releases(self, name, value):
        return self.releases(self.overlay(name + ".state", value, ["build"]).stdout)

    def reject(self, name, expected, args):
        result = self.helmfile(args, good=False)
        output = result.stdout + result.stderr
        write_text(self.path(name + ".log"), output)
        ensure(
            result.returncode != 0 and expected in output,
            "%s: expected rejection %r; evidence in %s\n%s" % (name, expected, self.dir, output),
        )
        return output

    def reject_overlay(self, name, expected, value, command=("build",)):
        path = self.write(name + ".json", value)
        return self.reject(name, expected, self.env_args("dev") + ["--state-values-file", path, *command])

    def yq(self, query, text):
        return self.run(["yq", "-o", "json", query], stdin=text).stdout

    def docs(self, text):
        result = self.run(["jq", "-s", "."], stdin=self.yq(".", text))
        return [doc for doc in json.loads(result.stdout) if doc is not None]

    def state(self, text):
        # `build` prints several YAML documents; the Helmfile state is the first
        # one that declares releases.
        states = [state for state in self.docs(text) if "releases" in state]
        return states[0]

    def releases(self, text):
        """Map release names to releases in the Helmfile state that `build` printed."""
        return {release["name"]: release for release in self.state(text)["releases"]}

    def jq(self, text, args, message, slurp=True):
        result = self.run(["jq", "-se" if slurp else "-e"] + args, stdin=text, good=False)
        ensure(result.returncode == 0, message + "\n" + result.stderr)

    def manifest_check(self, text, query, message, **variables):
        """Assert the jq query over the YAML documents in text; variables become jq string arguments."""
        args = []
        for name, value in variables.items():
            args += ["--arg", name, value]
        self.jq(self.yq(".", text), args + [query], message)

    def nro_env_check(self, text, query, message, **variables):
        """Assert the jq query over the NRO container's environment, as a name-to-value object."""
        self.manifest_check(text, _NRO_ENV + " | " + query, message, **variables)


def needs_of(release):
    return [name.split("/")[-1] for name in release.get("needs", [])]


def container_env(docs, kind=None):
    """Environment entries of the NRO Deployment's and every Job's containers."""
    result = []
    for doc in docs:
        if doc.get("kind") not in ["Deployment", "Job"] or (kind and doc["kind"] != kind):
            continue
        if doc["kind"] == "Deployment" and doc["metadata"]["name"] != "remediation-orchestrator":
            continue
        pod = doc["spec"]["template"]["spec"]
        for container in pod.get("initContainers", []) + pod["containers"]:
            result.extend(container.get("env", []))
    return result
