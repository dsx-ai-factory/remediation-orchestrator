# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check chart archive parity, capability requirements, and portable CI invocation.

The chart CI runner imports these tests, including checks of the shared test-only
Helm TOML oracle's duplicate rejection and integer precision. That oracle parses
rendered configuration for assertions; it is not the application's runtime parser.
"""

import glob
import os
import shutil
import sys
from pathlib import Path

from nrotest.chart import LOCAL, ROUTE, ROUTE_API, SECURE, SM_API, ChartTest, normalize
from nrotest.helpers import check, command, has, mkdir


def test_toml_oracle_valid():
    s = ChartTest()
    check.eq(s.toml_json("a = 1\nb = 2"), '{"a":1,"b":2}')


def test_toml_oracle_repeated_key():
    ChartTest().toml_json("a = 1\na = 2", expect_failure=True)


def test_toml_oracle_repeated_table():
    ChartTest().toml_json("[t]\nx = 1\n[t]\ny = 2", expect_failure=True)


def test_toml_oracle_integer_precision():
    check.eq(ChartTest().toml_json("n = 9007199254740993"), '{"n":9007199254740993}')


def test_optional_crd_capabilities_and_required_image():
    s = ChartTest()
    # Optional CRD kinds are checked exactly: the hint names the --api-versions string to pass,
    # and a bare group (or the other CRD's kind) does not satisfy the check.
    s.render(files=SECURE, api="none", error="--api-versions " + SM_API)
    s.render(files=SECURE, api="monitoring.coreos.com/v1", error="--api-versions " + SM_API)
    s.render(files=SECURE, api=ROUTE_API, error="--api-versions " + SM_API)
    s.render(files=ROUTE, api="none", error="--api-versions " + ROUTE_API)
    s.render(files=ROUTE, api="gateway.networking.k8s.io/v1", error="--api-versions " + ROUTE_API)
    s.render(files=ROUTE, api=SM_API, error="--api-versions " + ROUTE_API)
    s.helm("template", "custom", s.chart, error="image.repository is required")


def test_packaging():
    s = ChartTest()
    mkdir((s.tmp + "/package"))
    s.helm("package", s.chart, "--destination", s.tmp + "/package")
    archive = glob.glob(s.tmp + "/package/*.tgz")[0]
    s.helm("lint", "--strict", archive, "-f", s.chart + "/examples/local.yaml")
    s.helm(
        "template",
        "custom",
        archive,
        "--namespace",
        "custom-namespace",
        "-f",
        s.chart + "/examples/local.yaml",
        "--api-versions",
        SM_API,
        "--api-versions",
        ROUTE_API,
    )
    packaged = normalize(s.out)
    s.render(files=LOCAL)
    check.true(packaged == s.out, "Packaged chart differs from source")

    check.true(s.parsed_configs >= 1, "packaged/source TOML was not parsed")


def test_direct_suite_from_another_directory_with_spaces():
    s = ChartTest()
    original_root = os.getenv("NRO_HELM_ROOT", str(Path(__file__).resolve().parents[4]))
    root = s.tmp + "/module with spaces"
    mkdir(root + "/charts")
    mkdir(root + "/tests")
    shutil.copytree(
        original_root + "/charts/remediation-orchestrator",
        root + "/charts/remediation-orchestrator",
    )
    shutil.copytree(original_root + "/tests/nrotest", root + "/tests/nrotest")
    outside = s.tmp + "/another working directory"
    mkdir(outside)
    env = dict(s.env)
    env["NRO_HELM_ROOT"] = root
    result = command(
        [sys.executable, root + "/charts/remediation-orchestrator/ci/test.py", "test_toml_oracle_valid"],
        env=env,
        cwd=outside,
    )
    check.eq(result.returncode, 0, result.stderr)
    has(result.stderr, "Ran 1 test")
