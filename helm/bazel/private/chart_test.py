# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Tests the chart packager's chart versions, revision annotation, the default bundle tag,
values pinning with the pinned yq and subchart ordering, run with unittest."""

import io
import json
import os
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path

from python.runfiles import runfiles

from bazel.private.chart import annotate_revision, chart_version, copy_ordered, pin_values
from oci_spec import default_bundle_tag

DIGEST = "sha256:" + "0123456789abcdef" * 4
HEX = DIGEST.removeprefix("sha256:")
YQ = runfiles.Create().Rlocation(os.environ["YQ"])


class ChartVersionTest(unittest.TestCase):
    def test_release_version_from_stable_status(self):
        status = "STABLE_DATE 2026-10-29T12:00:00Z\nSTABLE_NRO_VERSION 0.11.0-rc.15\n"
        self.assertEqual(chart_version("0.1.0", DIGEST, status), "0.11.0-rc.15")

    def test_digest_version_ignores_date(self):
        self.assertEqual(chart_version("0.1.0", DIGEST, "STABLE_DATE 2026-10-29T12:00:00Z\n"), f"0.1.0-{HEX}")

    def test_pre_release_and_build_metadata(self):
        self.assertEqual(chart_version("0.1.0-rc.1+b.2", DIGEST), f"0.1.0-rc.1.{HEX}+b.2")
        self.assertEqual(chart_version("0.1.0+b.2", DIGEST), f"0.1.0-{HEX}+b.2")

    def test_release_version_must_be_semver(self):
        with self.assertRaises(SystemExit):
            chart_version("0.1.0", DIGEST, "STABLE_NRO_VERSION v0.11.0\n")


class DefaultBundleTagTest(unittest.TestCase):
    def test_release_version(self):
        self.assertEqual(default_bundle_tag("0.11.0", DIGEST), "0.11.0-bundled")

    def test_digest_version_keeps_hex_last(self):
        self.assertEqual(default_bundle_tag(f"0.1.0-{HEX}", DIGEST), f"0.1.0-bundled-{HEX}")
        self.assertEqual(default_bundle_tag(f"0.1.0-rc.1.{HEX}+b.2", DIGEST), f"0.1.0-rc.1_b.2-bundled-{HEX}")

    def test_other_digest(self):
        self.assertEqual(default_bundle_tag(f"0.1.0-{HEX}", "sha256:" + "f" * 64), f"0.1.0-{HEX}-bundled")

    def test_chart_only(self):
        self.assertEqual(default_bundle_tag("0.1.0"), "0.1.0-charts")
        self.assertEqual(default_bundle_tag("0.1.0+b.2"), "0.1.0_b.2-charts")


class PinValuesTest(unittest.TestCase):
    def pin(self, values):
        """Pins values.yaml text in a temporary chart directory; returns the result as JSON."""
        with tempfile.TemporaryDirectory() as chart:
            values_yaml = Path(chart) / "values.yaml"
            values_yaml.write_text(values)
            pin_values(YQ, Path(chart), DIGEST, {})
            output = subprocess.run(
                [YQ, "--output-format=json", ".", str(values_yaml)], capture_output=True, text=True, check=True
            )
        return json.loads(output.stdout)

    def test_alias_keeps_shared_anchor(self):
        values = self.pin(
            "base: &base\n  repository: common\n  digest: ''\n  tag: old\nimage: *base\notherImage: *base\n"
        )
        self.assertEqual(values["image"], {"repository": "common", "digest": DIGEST, "tag": ""})
        self.assertEqual(values["otherImage"], {"repository": "common", "digest": "", "tag": "old"})
        self.assertEqual(values["base"], {"repository": "common", "digest": "", "tag": "old"})

    def test_later_document_cannot_override_pin(self):
        values = self.pin(
            "image:\n  repository: nro\n  digest: ''\n  tag: v1\n---\nimage:\n  tag: later\nreplicaCount: 2\n"
        )
        self.assertEqual(values, {"image": {"repository": "nro", "digest": DIGEST, "tag": ""}, "replicaCount": 2})


class AnnotateRevisionTest(unittest.TestCase):
    CHART = "apiVersion: v2\nname: nro\nversion: 0.1.0\nannotations:\n  example.com/team: nro\n"
    REVISION = "0123456789abcdef0123456789abcdef01234567"

    def annotate(self, status, chart=CHART):
        """Annotates Chart.yaml text in a temporary chart directory; returns the result's text."""
        with tempfile.TemporaryDirectory() as directory:
            chart_yaml = Path(directory) / "Chart.yaml"
            chart_yaml.write_text(chart)
            annotate_revision(YQ, Path(directory), status, {})
            return chart_yaml.read_text()

    def annotations(self, text):
        with tempfile.NamedTemporaryFile("w", suffix=".yaml") as chart_yaml:
            chart_yaml.write(text)
            chart_yaml.flush()
            output = subprocess.run(
                [YQ, "--output-format=json", ".annotations", chart_yaml.name],
                capture_output=True,
                text=True,
                check=True,
            )
        return json.loads(output.stdout)

    def test_records_revision_beside_source_annotations(self):
        text = self.annotate(f"STABLE_DATE 2026-10-29T12:00:00Z\nSTABLE_NRO_REVISION {self.REVISION}\n")
        self.assertEqual(
            self.annotations(text),
            {"example.com/team": "nro", "org.opencontainers.image.revision": self.REVISION},
        )

    def test_replaces_source_revision_and_adds_annotations_map(self):
        chart = "apiVersion: v2\nname: nro\nversion: 0.1.0\n"
        self.assertEqual(
            self.annotations(self.annotate(f"STABLE_NRO_REVISION {self.REVISION}\n", chart)),
            {"org.opencontainers.image.revision": self.REVISION},
        )
        stale = chart + "annotations:\n  org.opencontainers.image.revision: old\n"
        self.assertEqual(
            self.annotations(self.annotate(f"STABLE_NRO_REVISION {self.REVISION}\n", stale)),
            {"org.opencontainers.image.revision": self.REVISION},
        )

    def test_without_revision_keeps_chart_unchanged(self):
        self.assertEqual(self.annotate("STABLE_NRO_VERSION 0.11.0\n"), self.CHART)

    def test_revision_must_be_a_full_commit(self):
        for revision in ("abc123", self.REVISION.upper(), self.REVISION + "0", '0" | .name = "x'):
            with self.subTest(revision=revision), self.assertRaises(SystemExit):
                self.annotate(f"STABLE_NRO_REVISION {revision}\n")


class CopyOrderedTest(unittest.TestCase):
    PARENT = ["p/Chart.yaml", "p/values.yaml"]
    ALPHA = ["p/charts/a/Chart.yaml", "p/charts/a/charts/c/Chart.yaml"]
    BETA = ["p/charts/b/Chart.yaml"]

    def copy(self, names):
        """Archives names in this order as Helm would, copies it; returns names and bytes."""
        with tempfile.TemporaryDirectory() as work:
            source, destination = Path(work) / "in.tgz", Path(work) / "out.tgz"
            with tarfile.open(source, "w:gz") as tar:
                for name in names:
                    member = tarfile.TarInfo(name)
                    member.size = len(name)
                    tar.addfile(member, io.BytesIO(name.encode()))
            copy_ordered(source, destination)
            with tarfile.open(destination, "r:gz") as tar:
                copied = [(member.name, tar.extractfile(member).read()) for member in tar]
            return copied, destination.read_bytes(), source.read_bytes()

    def test_subchart_order_is_canonical(self):
        forward, forward_bytes, _ = self.copy(self.PARENT + self.ALPHA + self.BETA)
        reverse, reverse_bytes, _ = self.copy(self.PARENT + self.BETA + self.ALPHA)
        expected = [(name, name.encode()) for name in self.PARENT + self.ALPHA + self.BETA]
        self.assertEqual(forward, expected)
        self.assertEqual(reverse, expected)
        self.assertEqual(forward_bytes, reverse_bytes)

    def test_one_subchart_keeps_helm_bytes(self):
        _, copied, source = self.copy(self.PARENT + self.BETA)
        self.assertEqual(copied, source)


if __name__ == "__main__":
    unittest.main()
