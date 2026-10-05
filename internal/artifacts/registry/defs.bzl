# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Helper functions for generating registry configs."""

load("@bazel_skylib//rules:write_file.bzl", "write_file")
load("//internal/artifacts:defs.bzl", "DEFAULT_HOST_BINARY_PLATFORMS", "host_binary_container_path")

def structure_test_config(name, binaries):
    """Generate container structure test config from binary targets.

    Args:
        name: Name of the generated config file target
        binaries: List of platform-specific binary targets (e.g., ["//pkg:bin_linux_x86_64"])
    """
    tests = []
    for target in binaries:
        bin_name = target.split(":")[-1]
        package = target.split(":")[0].lstrip("//")
        path = host_binary_container_path(package, bin_name)
        tests.append({
            "name": bin_name,
            "path": path,
            "shouldExist": True,
            "permissions": "-rwxr-xr-x",
        })

    config = json.encode_indent({
        "schemaVersion": "2.0.0",
        "fileExistenceTests": tests,
    })

    write_file(
        name = name,
        out = name + ".json",
        content = [config],
    )
