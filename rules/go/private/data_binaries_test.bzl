# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Fixtures for testing executable data packaging without compiling a service."""

def _fixture_executable_impl(ctx):
    executable = ctx.actions.declare_file(ctx.label.name)
    ctx.actions.write(executable, ctx.attr.content, is_executable = True)
    return [DefaultInfo(executable = executable)]

fixture_executable = rule(
    implementation = _fixture_executable_impl,
    executable = True,
    attrs = {"content": attr.string(mandatory = True)},
)

def _fixture_data_impl(ctx):
    data = ctx.actions.declare_file(ctx.label.name + ".txt")
    ctx.actions.write(data, "configuration\n")
    return [DefaultInfo(files = depset([data]))]

fixture_data = rule(implementation = _fixture_data_impl)

def _fixture_library_impl(_ctx):
    return [DefaultInfo()]

fixture_library = rule(
    implementation = _fixture_library_impl,
    attrs = {
        "data": attr.label_list(allow_files = True),
        "deps": attr.label_list(),
        "embed": attr.label_list(),
    },
)
