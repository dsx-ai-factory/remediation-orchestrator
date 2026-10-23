# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Adapt a test suite to Bazel's declared runfiles and pinned tool environment.

Stage sources and tools with private Helm homes before launching the requested
suite, and preserve failed validation evidence in Bazel's undeclared outputs.
"""

import os
from pathlib import Path
import shutil
import subprocess
import sys

from bazel.private.stage import Stage, isolate


def main():
    if not os.environ.get("TEST_TMPDIR") or len(sys.argv) < 2:
        raise SystemExit("run through bazel test: bazel_test.py SUITE [ARGS...]")
    temporary = Path(os.environ["TEST_TMPDIR"])
    root = temporary / "nro-helm"
    stage = Stage()
    stage.sources(root, os.environ["NRO_SOURCES"])
    stage.tools(
        temporary / "bin", {name: os.environ["NRO_" + name.upper()] for name in ("helm", "helmfile", "yq", "jq")}
    )
    if os.environ.get("NRO_UPSTREAM_CHARTS"):
        os.environ["NRO_UPSTREAM_CHARTS"] = str(
            stage.charts(temporary / "upstream-charts", os.environ["NRO_UPSTREAM_CHARTS"].split())
        )
    isolate(temporary / "home")
    os.environ.update(
        {
            "STATE_DIR": str(temporary / "state"),
            "NRO_HELM_ROOT": str(root),
            "PYTHONDONTWRITEBYTECODE": "1",
        }
    )
    result = subprocess.run([sys.executable, str(root / sys.argv[1]), *sys.argv[2:]], cwd=root)
    # The staged state directory is discarded with the sandbox. When validation
    # fails, copy its per-run evidence to Bazel's undeclared outputs so the
    # failure can be inspected after the test finishes.
    runs = temporary / "state/helmfile-validation/runs"
    outputs = os.environ.get("TEST_UNDECLARED_OUTPUTS_DIR")
    if result.returncode and runs.is_dir() and outputs:
        shutil.copytree(runs, Path(outputs) / "validate-runs", dirs_exist_ok=True)
    return result.returncode


if __name__ == "__main__":
    raise SystemExit(main())
