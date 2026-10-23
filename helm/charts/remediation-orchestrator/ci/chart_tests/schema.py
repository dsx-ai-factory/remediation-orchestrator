# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check chart value constraints and their schema or template error messages.

The chart CI runner imports these cases to exercise invalid inputs and valid
boundary values, including image references and Kubernetes metadata.
"""

from nrotest.chart import LOCAL, PROD, ChartTest, query
from nrotest.helpers import check, has, lacks


def label_count(text, label):
    return len([line for line in text.splitlines() if line.startswith("    " + label + ":")])


def test_invalid_values_and_schema():
    s = ChartTest()
    # Generated Service name
    s.neg('{"fullnameOverride":"1234"}', "must start with a lowercase letter to be a valid Kubernetes Service name")

    # image
    s.neg('{"image":{"repository":""}}', "image.repository is required", files=LOCAL)
    s.neg('{"image":{"tag":""}}', "exactly one of image.tag or image.digest", files=LOCAL)
    s.neg('{"image":{"digest":"sha256:' + "0" * 64 + '"}}', "exactly one of image.tag or image.digest", files=LOCAL)
    s.neg(
        '{"image":{"digest":"not-a-digest","tag":""}}',
        "at '/image/digest': 'not-a-digest' does not match pattern",
        files=LOCAL,
    )

    # required connection settings
    s.neg('{"database":{"existingSecret":""}}', "database.existingSecret is required", files=LOCAL)
    s.neg('{"temporal":{"address":""}}', "temporal.address is required", files=LOCAL)
    s.neg('{"temporal":{"namespace":""}}', "temporal.namespace is required", files=LOCAL)
    s.neg('{"publicUrl":"http://localhost:6787/path"}', "no path", files=LOCAL)
    s.neg('{"publicUrl":"localhost:6787"}', "at '/publicUrl': 'localhost:6787' does not match pattern", files=LOCAL)
    s.neg('{"serviceAccount":{"create":false}}', "serviceAccount.name is required", files=LOCAL)


def test_invalid_image_references():
    s = ChartTest()
    # Image references: repositories carry no tag or digest and are lowercase; the proxy image
    # takes exactly one of tag or digest, like the others.
    SHA = "sha256:" + "a" * 64
    for repository_key in ["image", "temporal.uiProxy.image", "tests.image"]:
        for repository in [
            "registry.example.org/team/App",
            "registry.example.org/team/app:1.0",
            ("registry.example.org/team/app@" + SHA),
            "Registry.example.org/team/app",
            "registry.example.org/team//app",
            "registry.example.org:/team/app",
            "a" * 256,
        ]:
            s.neg(
                query(
                    [
                        "jq",
                        "-cn",
                        "--arg",
                        "key",
                        repository_key,
                        "--arg",
                        "repository",
                        repository,
                        'setpath($key | split(".") + ["repository"]; $repository)',
                    ]
                ),
                "at '/" + repository_key.replace(".", "/") + "/repository'",
                files=PROD,
            )
        for repository in [
            "registry.example.org:5000/team/remediation-orchestrator",
            "[2001:db8::1]:5000/team/app",
            "localhost/a__b.c-d/e",
        ]:
            s.render(
                query(
                    [
                        "jq",
                        "-cn",
                        "--arg",
                        "key",
                        repository_key,
                        "--arg",
                        "repository",
                        repository,
                        'setpath($key | split(".") + ["repository"]; $repository)',
                    ]
                ),
                files=PROD,
            )
            has(
                s.out,
                ('image: "' + repository + ":"),
                ("repository " + repository + " must render for " + repository_key),
            )
    s.render('{"temporal":{"uiProxy":{"image":{"tag":"","digest":"' + SHA + '"}}}}', files=PROD)
    has(
        s.out,
        ('image: "nginxinc/nginx-unprivileged@' + SHA + '"'),
        "the proxy image must accept a digest without a tag",
    )
    lacks(s.out, "nginx-unprivileged:1.27")
    PROXY_IMAGE_ERROR = (
        "temporal.uiProxy.image requires exactly one of tag or digest; set tag to an empty string when you set digest"
    )
    s.guard('{"temporal":{"uiProxy":{"image":{"digest":"' + SHA + '"}}}}', PROXY_IMAGE_ERROR, files=PROD)
    s.guard('{"temporal":{"uiProxy":{"image":{"tag":""}}}}', PROXY_IMAGE_ERROR, files=PROD)
    s.guard(
        '{"temporal":{"uiProxy":{"image":{"repository":""}}}}',
        "temporal.uiProxy.image.repository is required when temporal.uiProxy.enabled=true",
        files=PROD,
    )


def test_invalid_label_and_annotation_keys():
    s = ChartTest()
    # Label and annotation keys: an optional DNS subdomain prefix of at most 253 characters, then a
    # name of at most 63 characters. The template names the map because the schema validator
    # reports map key errors at the wrong location.
    long_name = "n" * 63
    long_prefix = "p" * 63 + "." + "p" * 63 + "." + "p" * 63 + "." + "p" * 61
    s.render(
        query(
            [
                "jq",
                "-cn",
                "--arg",
                "name",
                long_name,
                "--arg",
                "prefix",
                long_prefix,
                '{commonLabels: {($name): "a", ($prefix + "/" + $name): "b", "example.com/Team_1.x": "c"}}',
            ]
        ),
        files=PROD,
    )
    s.jq_check(
        '\n  .[] | select(.kind == "Service") | .metadata.labels[$key] == "b"',
        "a 253-character prefix and a 63-character name must render",
        args=["--arg", "key", (long_prefix + "/" + long_name)],
    )
    for map_key in [
        "commonLabels",
        "commonAnnotations",
        "podLabels",
        "podAnnotations",
        "nodeSelector",
        "service.annotations",
        "ingress.annotations",
        "serviceAccount.annotations",
        "httpRoute.annotations",
        "metrics.serviceMonitor.labels",
        "temporal.uiProxy.networkPolicy.webPodSelector",
    ]:
        label_keys = ["bad key"]
        if map_key == "commonLabels":
            label_keys += [
                (long_name + "n"),
                (long_prefix + "p/name"),
                "Example.com/name",
                "example.com/",
                "/name",
                "a/b/c",
                "-name",
            ]
        for label_key in label_keys:
            s.guard(
                query(
                    [
                        "jq",
                        "-cn",
                        "--arg",
                        "map",
                        map_key,
                        "--arg",
                        "key",
                        label_key,
                        'setpath($map | split(".") + [$key]; "x")',
                    ]
                ),
                map_key
                + ' key "'
                + label_key
                + "\" is not a valid Kubernetes label or annotation key; use a name of at most 63 characters (letters, digits, '-', '_' and '.', starting and ending with a letter or digit), optionally after a lowercase DNS subdomain prefix and '/', for example example.com/team",
                files=PROD,
            )


def test_service_monitor_label_and_timeout_constraints():
    s = ChartTest()
    # ServiceMonitor labels merge into one map: no duplicate keys, metrics.serviceMonitor.labels
    # beats commonLabels, and chart-owned keys beat both.
    s.render(
        '{"commonLabels":{"team":"common","layer":"common"},"metrics":{"serviceMonitor":{"enabled":true,"labels":{"release":"prom","team":"monitor","app.kubernetes.io/name":"other","app.kubernetes.io/managed-by":"other"}}}}'
    )
    monitor = s.out.split("kind: ServiceMonitor", 1)[-1]
    monitor = monitor.split("spec:", 1)[0]
    for label in ["app.kubernetes.io/name", "app.kubernetes.io/managed-by", "team", "release", "layer"]:
        check.true(
            label_count(monitor, label) == 1,
            "ServiceMonitor label " + label + " must appear once:" + "\n" + monitor,
        )
    s.jq_check(
        """
  (.[] | select(.kind == "ServiceMonitor") | .metadata.labels) as $labels
  | $labels.team == "monitor" and $labels.layer == "common" and $labels.release == "prom"
    and $labels["app.kubernetes.io/name"] == "remediation-orchestrator" and $labels["app.kubernetes.io/managed-by"] == "Helm"
""",
        "ServiceMonitor label precedence is wrong",
    )

    # scrapeTimeout must not exceed interval, compared with Go duration parsing.
    SCRAPE_ERROR = "must not exceed metrics.serviceMonitor.interval"
    # Each pair is "scrapeTimeout/interval".
    for pair in ["1m/30s", "31s/30s", "1001ms/1s", "2h/1h"]:
        timeout, interval = pair.split("/", 1)
        s.guard(
            '{"metrics":{"serviceMonitor":{"enabled":true,"scrapeTimeout":"'
            + timeout
            + '","interval":"'
            + interval
            + '"}}}',
            "metrics.serviceMonitor.scrapeTimeout "
            + timeout
            + " "
            + SCRAPE_ERROR
            + " "
            + interval
            + "; Prometheus rejects a scrape timeout longer than the scrape interval, so lower scrapeTimeout or raise interval",
        )
    for pair in ["30s/30s", "1000ms/1s", "59s/1m", "90m/2h"]:
        timeout, interval = pair.split("/", 1)
        s.render(
            '{"metrics":{"serviceMonitor":{"enabled":true,"scrapeTimeout":"'
            + timeout
            + '","interval":"'
            + interval
            + '"}}}'
        )
        has(s.out, ("scrapeTimeout: " + timeout))

    # A disabled ServiceMonitor is not checked.
    s.render('{"metrics":{"serviceMonitor":{"scrapeTimeout":"1m","interval":"30s"}}}')


def test_invalid_legacy_and_unknown_values():
    s = ChartTest()
    # schema
    s.neg('{"madeUpValue":true}', "at '': additional properties 'madeUpValue' not allowed", files=LOCAL)

    # The legacy startup script loader is gone; its values are rejected, not ignored.
    s.neg(
        '{"scripts":{"mode":"configMap","bundledDemo":true}}',
        "at '': additional properties 'scripts' not allowed",
        files=LOCAL,
    )
    s.neg(
        '{"database":{"password":"secret"}}',
        "at '/database': additional properties 'password' not allowed",
        files=LOCAL,
    )
    s.neg('{"replicaCount":0}', "at '/replicaCount': minimum: got 0, want 1", files=LOCAL)
