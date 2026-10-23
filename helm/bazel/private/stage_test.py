# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Regression tests for Helm's Bazel staging helpers, run with unittest.

Check that manifest-only runfiles stage just the declared sources and that
isolation replaces caller Helm settings with temporary home paths.
"""

import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from python.runfiles import runfiles

from bazel.private.stage import Stage, isolate


class StageTest(unittest.TestCase):
    def test_manifest_only_declared_sources(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            declared = root / "declared.txt"
            declared.write_text("declared input")
            (root / "unrelated.txt").write_text("must not stage")
            sources = root / "sources"
            sources.write_text("charts/chart/values.yaml\tdependency/data/values.yaml\n")
            manifest = root / "MANIFEST"
            manifest.write_text(f"dependency/sources {sources}\ndependency/data/values.yaml {declared}\n")
            with patch("bazel.private.stage.runfiles.Create", return_value=runfiles.CreateManifestBased(str(manifest))):
                stage = Stage()
            destination = root / "staged"
            stage.sources(destination, "dependency/sources")
            self.assertEqual((destination / "charts/chart/values.yaml").read_text(), "declared input")
            self.assertEqual(
                [str(p.relative_to(destination)) for p in destination.rglob("*") if p.is_file()],
                ["charts/chart/values.yaml"],
            )

    def test_isolated_helm_homes(self):
        with (
            tempfile.TemporaryDirectory() as temporary,
            patch.dict(
                os.environ,
                dict.fromkeys(
                    (
                        "HELM_REPOSITORY_CONFIG",
                        "HELM_REPOSITORY_CACHE",
                        "HELM_CONTENT_CACHE",
                        "HELM_REGISTRY_CONFIG",
                        "HELM_PLUGINS",
                        "NRO_STATE_ROOT",
                    ),
                    "caller-config",
                ),
            ),
        ):
            isolate(temporary)
            self.assertEqual(os.environ["HOME"], temporary)
            self.assertEqual(os.environ["KUBECONFIG"], "")
            self.assertEqual(os.environ["HELMFILE_UPGRADE_NOTICE_DISABLED"], "true")
            self.assertNotIn("HELM_REGISTRY_CONFIG", os.environ)
            self.assertEqual(os.environ["HELM_CACHE_HOME"], temporary + "/.cache/helm")
            self.assertTrue(Path(os.environ["HELM_DATA_HOME"]).is_dir())


if __name__ == "__main__":
    unittest.main()
