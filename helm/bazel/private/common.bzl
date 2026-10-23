# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Helpers shared by the nro_helm rules and BUILD files. Private."""

visibility("//...")

# Pinned executables exposed through //tools, named as they appear on PATH.
TOOLS = ["helm", "helmfile", "jq", "kubectl", "oras", "yq"]

# Tools staged for chart and Helmfile suites.
RENDER_TOOLS = ["helm", "helmfile", "jq", "yq"]

def repo_relative(file):
    """The file's path relative to the root of the repository that owns it."""
    path = file.short_path
    if path.startswith("../"):
        return path.split("/", 2)[2]
    return path

def rlocationpath(ctx, file):
    """The file's runfiles path, as $(rlocationpath) gives it."""
    path = file.short_path
    if path.startswith("../"):
        return path[3:]
    return ctx.workspace_name + "/" + path

def source_manifest(ctx, files, name):
    """Writes the declared sources' repository-relative and runfiles paths."""
    manifest = ctx.actions.declare_file(name)
    ctx.actions.write(manifest, "".join([
        "{}\t{}\n".format(repo_relative(file), rlocationpath(ctx, file))
        for file in files
    ]))
    return manifest

def _nro_source_manifest_impl(ctx):
    manifest = source_manifest(ctx, ctx.files.srcs, ctx.label.name + ".sources")
    return [DefaultInfo(
        files = depset([manifest]),
        runfiles = ctx.runfiles(files = [manifest] + ctx.files.srcs),
    )]

nro_source_manifest = rule(
    implementation = _nro_source_manifest_impl,
    doc = "A staging manifest with only the declared sources in its runfiles.",
    attrs = {"srcs": attr.label_list(allow_files = True, mandatory = True)},
)
