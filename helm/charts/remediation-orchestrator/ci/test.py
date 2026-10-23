# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run chart regressions through an explicit list of component suite imports.

The shared nrotest runner collects tests from those modules and runs all tests,
or only the existing test names supplied as arguments. This entrypoint serves
both Bazel chart tests and direct Python invocation.
"""

import importlib
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))
sys.path.insert(0, str(Path(__file__).resolve().parent))

from nrotest.helpers import run_suite

SUITES = (
    "auth_validation",
    "authentication",
    "examples",
    "extension_collisions",
    "extension_config",
    "extensions",
    "managed_config",
    "network",
    "packaging",
    "proxy",
    "schema",
    "workload",
)


if __name__ == "__main__":
    modules = tuple(importlib.import_module("chart_tests." + name) for name in SUITES)
    run_suite(globals(), min_negatives=580, modules=modules)
