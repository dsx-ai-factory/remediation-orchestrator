# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Keep the NRO utility layer from replacing packages provided by the runtime base."""

load("@aspect_bazel_lib//lib:transitions.bzl", "platform_transition_filegroup")
load("@rules_python//python:defs.bzl", "py_test")

# Intersection of the pinned base's dpkg status and the Noble utility locks
# on both architectures. Recheck this set when refreshing either input.
_BASE_PACKAGES = [
    "dpkg",
    "gcc-14-base",
    "init-system-helpers",
    "libacl1",
    "libblkid1",
    "libbz2-1.0",
    "libc6",
    "libcom-err2",
    "libcrypt1",
    "libdb5.3t64",
    "libffi8",
    "libgcc-s1",
    "libgcrypt20",
    "libgmp10",
    "libgnutls30t64",
    "libgpg-error0",
    "libhogweed6t64",
    "libidn2-0",
    "liblz4-1",
    "liblzma5",
    "libmd0",
    "libmount1",
    "libnettle8t64",
    "libp11-kit0",
    "libpcre2-8-0",
    "libselinux1",
    "libssl3t64",
    "libstdc++6",
    "libtasn1-6",
    "libtinfo6",
    "libunistring5",
    "libzstd1",
    "perl-base",
    "tar",
    "zlib1g",
]

# libgomp1 and perl require exact versions of gcc-14-base and perl-base.
# Replace the matching Perl libraries and modules together with perl.
_MATCHED_PACKAGES = [
    "libgomp1",
    "libperl5.38t64",
    "perl",
    "perl-modules-5.38",
]

def _runtime_packages_impl(ctx):
    excluded = {f: True for f in ctx.files.exclude}
    files = [f for f in ctx.files.srcs if f not in excluded]
    return [DefaultInfo(files = depset(files + ctx.files.replacements))]

_runtime_packages = rule(
    implementation = _runtime_packages_impl,
    attrs = {
        "exclude": attr.label_list(),
        "replacements": attr.label_list(),
        "srcs": attr.label_list(),
    },
)

def runtime_packages(name, srcs):
    """Select individual payloads without excluding their transitive dependencies."""
    cpus = {"@platforms//cpu:arm64": "arm64", "@platforms//cpu:x86_64": "amd64"}
    _runtime_packages(
        name = name,
        srcs = srcs,
        exclude = select({
            cpu: [
                "@debian_curl_index_noble_{0}//{1}/{0}:data".format(arch, pkg)
                for pkg in _BASE_PACKAGES + _MATCHED_PACKAGES
            ]
            for cpu, arch in cpus.items()
        }),
        replacements = select({
            cpu: ["@nro_runtime_apt//{}/{}:data".format(pkg, arch) for pkg in _MATCHED_PACKAGES]
            for cpu, arch in cpus.items()
        }),
    )

def runtime_test(name, arch, platform):
    """Run Python on the host and select the image inputs for one Linux platform."""
    base = name + "_base"
    overlay = name + "_overlay"
    for target, src in [(base, "@nro_ubuntu_noble"), (overlay, ":nro_apt_packages")]:
        platform_transition_filegroup(
            name = target,
            testonly = True,
            srcs = [src],
            target_platform = platform,
        )

    lock = "//validation/images/debian_curl/apt:packages_nro.lock.json"
    py_test(
        name = name,
        size = "medium",
        srcs = ["runtime_test.py"],
        main = "runtime_test.py",
        args = [
            arch,
            "$(rootpath :%s)" % base,
            "$(rootpath :%s)" % overlay,
            "$(rootpath %s)" % lock,
        ],
        data = [":" + base, ":" + overlay, lock],
    )
