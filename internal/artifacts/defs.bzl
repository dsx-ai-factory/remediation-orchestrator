# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Macros for building maestro host binaries (cross-platform artifacts).

Host binaries are Go binaries built for multiple platforms that get bundled into
OCI images at /host_binaries/{package}/. They are automatically collected by the
data_binaries aspect when added to a go_library's data attribute.

Example:
    # In src/mypackage/BUILD.bazel
    maestro_host_binary(
        name = "mytool_bin",
        library = ":mytool_lib",
    )

    # In a library that needs the tool at runtime
    go_library(
        name = "mylib",
        data = ["//src/mypackage:mytool_bin"],  # Auto-collected into OCI image
    )

Container paths:
    /host_binaries/src/mypackage/mytool_bin_linux_x86_64
    /host_binaries/src/mypackage/mytool_bin_linux_arm64
    /host_binaries/src/mypackage/mytool_bin_macos_x86_64
    /host_binaries/src/mypackage/mytool_bin_macos_arm64
"""

load("@rules_go//go:def.bzl", "GoInfo", "go_binary", "go_cross_binary")

BINARY_SUFFIX = "_bin"

# Provider that marks a target as a host binary, enabling the data_binaries
# aspect to route it to /host_binaries/{package}/ instead of /bin/.
HostBinaryInfo = provider(
    doc = "Metadata for host binaries to be collected by the data binaries aspect",
    fields = {
        "binaries": "depset of platform-specific binary files",
        "container_dir": "container directory path (e.g., /host_binaries/.../hello)",
    },
)

def _host_binary_group_impl(ctx):
    """Rule that wraps platform binaries with HostBinaryInfo."""
    return [
        DefaultInfo(files = depset(ctx.files.srcs)),
        HostBinaryInfo(
            binaries = depset(ctx.files.srcs),
            container_dir = ctx.attr.container_dir,
        ),
    ]

host_binary_group = rule(
    implementation = _host_binary_group_impl,
    attrs = {
        "srcs": attr.label_list(allow_files = True),
        "container_dir": attr.string(mandatory = True),
    },
    doc = "Groups platform binaries and provides HostBinaryInfo for aspect collection.",
)

CONTAINER_HOST_BINARY_PATH_PREFIX = "/host_binaries"

DEFAULT_HOST_BINARY_PLATFORMS = [
    "//platforms:linux_x86_64",
    "//platforms:linux_arm64",
    "//platforms:macos_x86_64",
    "//platforms:macos_arm64",
]

def _gen_main_impl(ctx):
    """Generate main.go from a go_library that exports Binary variable."""
    lib = ctx.attr.library

    # Get GoInfo provider for import path
    go_lib = lib[GoInfo]

    # Output file
    out = ctx.actions.declare_file(ctx.label.name + "_main.go")

    # Run generator - just needs import path
    ctx.actions.run(
        inputs = [],
        outputs = [out],
        executable = ctx.executable._generator,
        arguments = [
            "-importpath",
            go_lib.importpath,
            "-out",
            out.path,
        ],
        mnemonic = "GenMain",
    )

    return [DefaultInfo(files = depset([out]))]

gen_main = rule(
    implementation = _gen_main_impl,
    attrs = {
        "library": attr.label(
            mandatory = True,
            providers = [GoInfo],
            doc = "The go_library that implements BinaryRunner",
        ),
        "_generator": attr.label(
            default = "//internal/artifacts/gen",
            executable = True,
            cfg = "exec",
        ),
    },
)

def host_binary_package_dir(package):
    """Returns the container package directory for host binaries.

    Args:
        package: Package name (e.g., "internal/artifacts/examples/hello")

    Returns:
        Package directory path (e.g., "/host_binaries/internal/artifacts/examples/hello")
    """
    return CONTAINER_HOST_BINARY_PATH_PREFIX + "/" + package

def host_binary_container_path(package, name):
    """Returns the container path for a host binary.

    Args:
        package: Package name (e.g., "internal/artifacts/examples/hello")
        name: Binary name (e.g., "hello_bin")

    Returns:
        Full container path (e.g., "/host_binaries/internal/artifacts/examples/hello/hello_bin")
    """
    return host_binary_package_dir(package) + "/" + name

def maestro_host_binary(name, library, platforms = None, **kwargs):
    """Create cross-platform binaries from a go_library that implements BinaryRunner.

    The main target `name` is a host_binary_group that provides HostBinaryInfo,
    which allows the data_binaries aspect to automatically collect these binaries
    and place them in the correct container path (/host_binaries/{package}/).

    Args:
        name: Name of the binary target
        library: Label of the go_library implementing BinaryRunner
        platforms: List of platform targets (defaults to DEFAULT_HOST_BINARY_PLATFORMS)
        **kwargs: Additional arguments passed to go_binary
    """
    platforms = platforms or DEFAULT_HOST_BINARY_PLATFORMS

    gen_name = name + "_gen_main"
    base_name = name + "_base"

    # Generate main.go (once, shared by all platforms)
    gen_main(
        name = gen_name,
        library = library,
    )

    # Build base binary (used for cross-compilation)
    go_binary(
        name = base_name,
        srcs = [gen_name],
        deps = [library],
        **kwargs
    )

    platform_binaries = []

    # Build binary for each platform using go_cross_binary
    for platform in platforms:
        # Extract platform name from target (e.g., "//platforms:linux_x86_64" -> "linux_x86_64")
        platform_name = platform.split(":")[-1]
        target_name = name + "_" + platform_name

        go_cross_binary(
            name = target_name,
            target = base_name,
            platform = platform,
            **{k: v for k, v in kwargs.items() if k in ["visibility"]}
        )
        platform_binaries.append(target_name)

    # Create main target with HostBinaryInfo for aspect collection
    host_binary_group(
        name = name,
        srcs = platform_binaries,
        container_dir = host_binary_package_dir(native.package_name()),
        **{k: v for k, v in kwargs.items() if k in ["visibility"]}
    )
