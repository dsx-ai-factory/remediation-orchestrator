# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Validate Helmfile extension settings with Helm's own chart-schema validator.

The extension-schema-check command builds a temporary chart from schema and
settings JSON on stdin, avoiding a separate Python validation implementation.
Schema findings return on stdout with success status for the calling state
check to report; operational failures remain command errors.
"""

import os
from pathlib import Path
import shutil
import sys
import tempfile
import time

from .process import emit, run

HELM_TIMEOUT_SECONDS = 300


def check(args: list[str]) -> int:
    helm = os.environ.get("HELMFILE_HELM_BINARY") or "helm"
    helm_path = shutil.which(helm)
    if not helm_path:
        print(f"extension-schema-check: {helm} is required to validate a state schema", file=sys.stderr)
        return 2
    schema = sys.stdin.buffer.readline().rstrip(b"\n")
    # Shell command substitution removed trailing newlines, not other whitespace.
    settings = sys.stdin.buffer.read().rstrip(b"\n")
    if args or not schema or not settings:
        print(
            "extension-schema-check expects the schema JSON on stdin line 1 and the settings JSON after it",
            file=sys.stderr,
        )
        return 2
    with tempfile.TemporaryDirectory(prefix="extension-state.") as directory:
        path = Path(directory)
        (path / "Chart.yaml").write_text("apiVersion: v2\nname: extension-state\nversion: 0.1.0\n")
        (path / "values.yaml").write_text("{}\n")
        (path / "values.schema.json").write_bytes(schema + b"\n")
        (path / "values.json").write_bytes(settings + b"\n")
        result = run(
            [helm_path, "template", "extension-state", directory, "--values", str(path / "values.json")],
            deadline=time.monotonic() + HELM_TIMEOUT_SECONDS,
        )
    if result.returncode == 0:
        return 0
    if result.returncode == 124:
        print(f"Helm schema validation did not finish within {HELM_TIMEOUT_SECONDS}s", file=sys.stderr)
        return 3
    # Findings protocol: a schema rejection is a validation result, not a task
    # failure. Report Helm's explanation on stdout with status 0 so the calling
    # Helmfile state check can show it; anything else is an operational error.
    if b"values don't meet the specifications of the schema" in result.stderr:
        emit(result.stderr)
        return 0
    emit(result.stderr, error=True)
    return 3
