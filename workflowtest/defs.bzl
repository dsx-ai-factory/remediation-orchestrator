# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Bazel surface for production Maestro workflow tests."""

load("//rules/go:defs.bzl", "go_test")

def maestro_workflow_test(
        name,
        srcs,
        script,
        config,
        deps = [],
        embed = ["//workflowtest"]):
    """Creates one isolated, local-only production Maestro workflow test.

    Args:
      name: Test target name.
      srcs: Caller assertion sources.
      script: One public-safe Starlark fixture loaded through the production folder loader.
      config: One public-safe TOML template containing {{SIMULATOR_URL}} exactly once.
      deps: Go dependencies required by the caller assertions and simulator.
      embed: Go libraries compiled into the test package.
    """
    go_test(
        name = name,
        srcs = srcs,
        data = [
            script,
            config,
            "//cmd/maestro:maestro",
            "//internal/dbtest",
            "//third_party/embedded_postgres",
        ],
        env = {
            "MAESTRO_WORKFLOW_TEST_BINARY": "$(rlocationpath //cmd/maestro:maestro)",
            "MAESTRO_WORKFLOW_TEST_CONFIG": "$(rlocationpath %s)" % config,
            "MAESTRO_WORKFLOW_TEST_SCRIPT": "$(rlocationpath %s)" % script,
        },
        embed = embed,
        size = "large",
        tags = [
            "cpu:2",
            "no-remote",
        ],
        timeout = "long",
        use_default_xunit_viewer = True,
        deps = deps,
    )
