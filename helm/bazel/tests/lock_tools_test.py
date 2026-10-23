# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Gate consistency between upstream tool versions and Bazel-pinned executables.

This unittest entrypoint runs the Helm and Helmfile binaries supplied as Bazel
runfiles and compares their reported versions with upstream.lock.json.
It catches disagreement with bazel/tools.lock.json without downloading tools.
"""

import json
import os
from pathlib import Path
import subprocess
import unittest

from python.runfiles import runfiles


class LockToolsTest(unittest.TestCase):
    def test_versions(self):
        files = runfiles.Create()
        lock_path = Path(files.Rlocation(os.environ["UPSTREAM_LOCK"]))
        locked = json.loads(lock_path.read_text())["tools"]
        env = os.environ | {"HOME": os.environ["TEST_TMPDIR"], "HELMFILE_UPGRADE_NOTICE_DISABLED": "true"}
        for tool, arguments, prefix in (
            ("helm", ["version", "--template", "{{ .Version }}"], "v"),
            ("helmfile", ["version", "-o", "short"], ""),
        ):
            binary = files.Rlocation(os.environ[tool.upper()])
            completed = subprocess.run(
                [binary, *arguments],
                check=True,
                env=env,
                capture_output=True,
                text=True,
            )
            actual_version = completed.stdout.strip()
            self.assertEqual(
                prefix + locked[tool],
                actual_version,
                f"upstream.lock.json tools.{tool} disagrees with bazel/tools.lock.json",
            )


if __name__ == "__main__":
    unittest.main()
