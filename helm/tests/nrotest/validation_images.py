# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run Helmfile regression checks for image wiring and managed-chart passthroughs.

The validate.py entrypoint calls these checks with a shared Stack to render
overlays, verify locked chart archives and assert image references in manifests.
Passthrough case catalogs supply the render matrix and queries; this module
executes them and checks the collector's nested configuration.
"""

import json
import sys

from nrotest.cache import verify_lock
from nrotest.cases_common import IMAGES_QUERY, RENDER
from nrotest.cases_passthrough import PASSTHROUGH_CHECKS, PASSTHROUGH_RENDERS
from nrotest.helpers import read_text
from nrotest.validation_helpers import ensure

# Every locked image on exactly the containers that run it. Arguments: the lock's images, and
# $web "true" when the render includes the Temporal web UI.
IMAGE_WIRING_QUERY = (
    IMAGES_QUERY
    + """ as $images
  | ["nro-temporal-frontend", "nro-temporal-history", "nro-temporal-matching", "nro-temporal-worker"] as $names
  | [$images[] | select(.pod | IN($names[]))] as $servers
  | [$images[] | select(.pod | startswith("nro-bootstrap-temporal-"))] as $bootstrap
  | ($servers | map(.pod) | unique) == $names
    and ($servers | all(.image == $server))
    and ([$images[] | select(.pod == "nro-temporal-web") | .image] == (if $web == "true" then [$ui] else [] end))
    and ($bootstrap | length) == 1
    and $bootstrap[0].name == "temporal"
    and $bootstrap[0].image == $tools
    and [$images[] | select(.pod == "nro-collector") | .image] == [$collector]
"""
)


def check_images(stack):
    digest = "sha256:" + "a" * 64
    # One top-level image reference, by tag or digest, reaches the NRO
    # Deployment, the bootstrap migrator and its PostgreSQL readiness check.
    for mode in ["tag", "digest"]:
        image = {
            "repository": "registry.example.org:5000/team/remediation-orchestrator",
            "tag": "test" if mode == "tag" else "",
            "digest": digest if mode == "digest" else "",
        }
        reference = image["repository"] + (":" + image["tag"] if mode == "tag" else "@" + digest)
        manifest = stack.overlay(
            "shared-image-" + mode,
            {"image": image},
            ["-l", "name=remediation-orchestrator", "-l", "name=nro-bootstrap"] + RENDER,
            environment="local",
        ).stdout
        for container in ["remediation-orchestrator", "migrate", "wait-postgres"]:
            stack.manifest_check(
                manifest,
                '[.[] | select(.kind == "Deployment" or .kind == "Job") | .spec.template.spec | '
                "(.containers + (.initContainers // []))[] | select(.name == $name) | .image] "
                "== [$image]",
                "shared image mismatch: " + container,
                name=container,
                image=reference,
            )
    # Both database hooks must target the configured operator even when it is not installed
    # by this stack. With install enabled, the rendered Deployment must have the same name.
    # The gate's Deployment argument follows the ["-I", "../scripts", task, namespace] prefix.
    for install in ["true", "false"]:
        for deployment in ["cnpg-cloudnative-pg", "postgres-operator-cloudnative-pg", "a" * 63]:
            releases = stack.releases(
                stack.helmfile(
                    [
                        "-e",
                        "local",
                        "--state-values-set",
                        "cnpg.install=" + install + ",cnpg.operatorDeployment=" + deployment,
                        "build",
                    ],
                    stdout="operator-name.state.yaml",
                    stderr="operator-name.state.log",
                ).stdout
            )
            ensure(
                ("cnpg" in releases) == (install == "true")
                and [releases[name]["hooks"][0]["args"][4] for name in ["nro-db", "nro-temporal-db"]]
                == [deployment, deployment],
                "CNPG install=%s did not target Deployment %s in both database hooks" % (install, deployment),
            )
            if install == "true":
                manifests = stack.helmfile(
                    ["-e", "local", "-l", "name=cnpg", "--state-values-set", "cnpg.operatorDeployment=" + deployment]
                    + RENDER,
                    stdout="operator-name.manifests.yaml",
                    stderr="operator-name.render.log",
                ).stdout
                ensure(
                    [doc["metadata"]["name"] for doc in stack.docs(manifests) if doc.get("kind") == "Deployment"]
                    == [deployment],
                    "CNPG Deployment does not match gate target " + deployment,
                )
    # CNPG operator: a registry host with a port survives the split into
    # chart repository/tag values and back into the rendered image.
    reference = "registry.example.org:5000/team/operator:1.30.1"
    values_path = stack.path("cnpg-port.yaml")
    args = ["-e", "local", "-l", "name=cnpg", "--state-values-set", "cnpg.expectedImage=" + reference]
    stack.helmfile(
        args + ["write-values", "--skip-deps", "--output-file-template", values_path],
        stdout="cnpg-port.stdout",
        stderr="cnpg-port.log",
    )
    ensure(
        json.loads(stack.yq('.image.repository + ":" + .image.tag', read_text(values_path))) == reference,
        "CNPG values lost registry port",
    )
    manifest = stack.helmfile(args + RENDER, stdout="cnpg-port.manifests.yaml", stderr="cnpg-port.manifests.log").stdout
    stack.manifest_check(
        manifest,
        '[.[] | select(.kind == "Deployment") | .spec.template.spec.containers[] | select(.name == "manager") | .image] == [$image]',
        "CNPG deployment image mismatch",
        image=reference,
    )
    for reference in ["registry.example.org:5000/team/operator", "operator:", "operator:bad tag", "operator@" + digest]:
        stack.reject(
            "cnpg-invalid",
            "cnpg.expectedImage must be repository:tag when cnpg.install is true",
            ["-e", "local", "--state-values-set", "cnpg.expectedImage=" + reference, "build"],
        )
    # A digest-pinned operator image is passed through to both PostgreSQL gates.
    reference = "ghcr.io/cloudnative-pg/cloudnative-pg@sha256:" + "b" * 64
    state = stack.helmfile(
        stack.env_args("dev") + ["--state-values-set", "cnpg.expectedImage=" + reference, "build"],
        stdout="cnpg-digest.state.yaml",
        stderr="cnpg-digest.state.log",
    ).stdout
    releases = stack.releases(state)
    ensure(
        all(reference in releases[name]["hooks"][0]["args"] for name in ["nro-db", "nro-temporal-db"]),
        "CNPG digest not passed to both gates",
    )
    # PostgreSQL images must carry a PostgreSQL version in the tag.
    for reference in [
        "registry.example.org:5000/pg/postgresql:16.6-bookworm",
        "registry.example.org:5000/pg/postgresql:16@" + digest,
        "ghcr.io/cloudnative-pg/postgresql:17beta1",
        "ghcr.io/cloudnative-pg/postgresql:17rc1",
    ]:
        manifest = stack.helmfile(
            ["-e", "local", "-l", "name=nro-db", "--state-values-set", "postgresql.image=" + reference] + RENDER,
            stdout="postgres-image.yaml",
            stderr="postgres-image.log",
        ).stdout
        stack.manifest_check(
            manifest,
            '[.[] | select(.kind == "Cluster" and .metadata.name == "nro-db") | .spec.imageName] == [$image]',
            "PostgreSQL versioned image changed",
            image=reference,
        )
    for tag in ["latest", "bookworm", "16.bookworm"]:
        stack.reject(
            "postgres-unversioned-" + tag,
            "postgresql.image tag must start with a PostgreSQL version",
            ["-e", "local", "--state-values-set", "postgresql.image=ghcr.io/cloudnative-pg/postgresql:" + tag, "build"],
        )
    # External database: no managed cluster, but the bootstrap migrator and its
    # readiness probe must still run the shared app image.
    external = {
        "database": {"mode": "external", "existingSecret": "shared-db-app"},
        "temporal": {"mode": "external", "address": "temporal.example.invalid:7233", "web": False},
        "cnpg": {"install": False},
    }
    path = stack.write("postgres-external.json", external)
    stack.helmfile(
        [
            "-e",
            "local",
            "--state-values-file",
            path,
            "--state-values-set",
            "postgresql.image=ghcr.io/cloudnative-pg/postgresql@" + digest,
            "build",
        ],
        stdout="postgres-external.state.yaml",
        stderr="postgres-external.state.log",
    )
    for tag, image_digest in [("", digest), ("test", "")]:
        image = {"repository": "registry.example.org:5000/nro", "tag": tag, "digest": image_digest}
        reference = image["repository"] + ("@" + image_digest if image_digest else ":" + tag)
        manifest = stack.overlay(
            "postgres-readiness",
            {**external, "image": image},
            ["-l", "name=nro-bootstrap"] + RENDER,
            environment="local",
        ).stdout
        stack.manifest_check(
            manifest,
            '[.[] | select(.kind == "Job") | .spec.template.spec | '
            '(.containers + (.initContainers // []))[] | select(.name == "migrate" or .name == "wait-postgres") | .image] '
            "| length == 2 and all(. == $image)",
            "external PostgreSQL readiness and migration must share the app image",
            image=reference,
        )
    for reference in [
        "ghcr.io/cloudnative-pg/postgresql@sha512:" + "a" * 128,
        "ghcr.io/cloudnative-pg/postgresql@sha256:abc",
    ]:
        stack.reject(
            "postgres-invalid",
            "postgresql.image digest references must be repository@sha256",
            ["-e", "local", "--state-values-set", "postgresql.image=" + reference, "build"],
        )
    # Defaults agree with the upstream lock, and the cached archives match it.
    defaults = read_text(stack.root + "/helmfile/environments/defaults.yaml")
    for key, query in [["cnpgOperator", ".cnpg.expectedImage"], ["postgresql", ".postgresql.image"]]:
        ensure(
            json.loads(stack.yq(query, defaults)) == stack.lock["images"][key],
            "default image does not match lock: " + key,
        )
    verify_lock(stack.lock, stack.env["HELM_CACHE_HOME"] + "/content")
    sys.stdout.write("Helmfile image, registry port and upstream lock checks passed\n")


def check_passthrough(stack):
    images = stack.lock["images"]
    # dev keeps the default temporal.web: false; local turns the web UI on.
    for environment, web in [["dev", "false"], ["local", "true"]]:
        manifest = stack.evidence(environment + ".manifests.yaml")
        stack.manifest_check(
            manifest,
            IMAGE_WIRING_QUERY,
            environment + " render does not wire the locked images to their containers",
            server=images["temporalServer"],
            ui=images["temporalUi"],
            tools=images["temporalAdminTools"],
            collector=images["collector"],
            web=web,
        )
    for name, payload, *args in PASSTHROUGH_RENDERS:
        stack.overlay("pt-" + name, payload, args + RENDER)
    for name, message, *args in PASSTHROUGH_CHECKS:
        stack.jq(stack.yq(".", stack.evidence("pt-" + name + ".yaml")), args, message)
    manifest = stack.evidence("pt-collector-exporter.yaml")
    relay = json.loads(
        stack.yq('select(.kind == "ConfigMap" and .metadata.name == "nro-collector") | .data.relay', manifest)
    )
    stack.jq(
        stack.yq(".", relay),
        [
            (
                '.exporters.otlphttp.endpoint == "https://otel.example.org:4318"'
                ' and .service.pipelines.traces.exporters == ["otlphttp"]'
                ' and .service.pipelines.traces.receivers == ["otlp"]'
                ' and .service.pipelines.metrics.exporters == ["debug"]'
                ' and (.receivers.otlp.protocols.http.endpoint | endswith(":4318"))'
            )
        ],
        "collector exporter passthrough lost wired defaults",
        slurp=False,
    )
    sys.stdout.write("Helmfile managed chart passthrough and runtime image overrides passed\n")
