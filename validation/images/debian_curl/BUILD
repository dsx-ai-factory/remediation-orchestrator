# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

load("@rules_oci//oci:defs.bzl", "oci_image")
load("@rules_pkg//pkg:tar.bzl", "pkg_tar")
load("//validation/images/debian_curl/apt:packages.bzl", apt_packages = "packages")

pkg_tar(
    name = "apt_jammy_packages",
    tags = ["no-cache"],
    deps = select({
        "@platforms//cpu:x86_64": [
            "@debian_curl_index_jammy_amd64//{}/amd64".format(pkg)
            for pkg in apt_packages
        ],
        "@platforms//cpu:arm64": [
            "@debian_curl_index_jammy_arm64//{}/arm64".format(pkg)
            for pkg in apt_packages
        ],
    }),
)

pkg_tar(
    name = "noble_apt_packages",
    tags = ["no-cache"],
    deps = select({
        "@platforms//cpu:x86_64": [
            "@debian_curl_index_noble_amd64//{}/amd64".format(pkg)
            for pkg in apt_packages
        ],
        "@platforms//cpu:arm64": [
            "@debian_curl_index_noble_arm64//{}/arm64".format(pkg)
            for pkg in apt_packages
        ],
    }),
)

# Newer ubuntu/debian distro docker images symlink /bin -> /usr/bin
# but this breaks with some apt packages, since they're just unpacking
# tars, and some of them still have binaries in /bin.
# Unfortunately, some scripts call tools with absolute paths (e.g. /bin/bash), so we need to symlink them from /usr/bin back to /bin.
pkg_tar(
    name = "bin_symlinks",
    package_dir = "/bin",
    symlinks = {
        "/bin/bash": "/usr/bin/bash",
        "/bin/sh": "/usr/bin/sh",
    },
    tags = ["no-cache"],
)

oci_image(
    name = "jammy",
    base = select({
        "@platforms//cpu:x86_64": "@ubuntu_22_04_amd64",
        "@platforms//cpu:arm64": "@ubuntu_22_04_arm64",
    }),
    tags = ["no-cache"],
    tars = [
        ":apt_jammy_packages",
        ":bin_symlinks",
    ],
    visibility = ["//visibility:public"],
)

oci_image(
    name = "noble",
    base = select({
        "@platforms//cpu:x86_64": "@ubuntu_24_04_amd64",
        "@platforms//cpu:arm64": "@ubuntu_24_04_arm64",
    }),
    tags = ["no-cache"],
    tars = [
        ":noble_apt_packages",
        ":bin_symlinks",
    ],
    visibility = ["//visibility:public"],
)
