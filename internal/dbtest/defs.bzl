# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Rules for creating pre-migrated postgres databases."""

def _premigrated_postgres_impl(ctx):
    """Creates a pre-migrated postgres database directory."""

    output_dir = ctx.actions.declare_directory(ctx.attr.name)

    postgres_files = ctx.files.postgres_binaries
    if not postgres_files:
        fail("No files found in postgres_binaries")

    postgres_dir = postgres_files[0].dirname

    wrapper_script = ctx.actions.declare_file("{}_wrapper.sh".format(ctx.label.name))
    ctx.actions.write(
        output = wrapper_script,
        content = """#!/bin/bash
set -e
{tool} \
  --postgres-path {postgres_dir} \
  --output-path {output_dir}
""".format(
            tool = ctx.executable._premigrate_tool.path,
            postgres_dir = postgres_dir,
            output_dir = output_dir.path,
        ),
        is_executable = True,
    )

    stdout = ctx.actions.declare_file("{}.out.log".format(ctx.label.name))
    stderr = ctx.actions.declare_file("{}.err.log".format(ctx.label.name))

    ctx.actions.run(
        inputs = postgres_files + [wrapper_script],
        outputs = [output_dir, stdout, stderr],
        executable = ctx.executable._quiet_runner,
        arguments = [
            stdout.path,
            stderr.path,
            wrapper_script.path,
        ],
        tools = [ctx.executable._premigrate_tool],
        mnemonic = "PremigrateDB",
        progress_message = "Creating pre-migrated database %s" % ctx.attr.name,
    )

    return [
        DefaultInfo(files = depset([output_dir])),
        OutputGroupInfo(
            logs = depset([stdout, stderr]),
        ),
    ]

premigrated_postgres = rule(
    implementation = _premigrated_postgres_impl,
    attrs = {
        "postgres_binaries": attr.label(
            mandatory = True,
            allow_files = True,
            doc = "The postgres binaries to use",
        ),
        "_premigrate_tool": attr.label(
            default = "//internal/dbtest/cmd/premigrate",
            executable = True,
            cfg = "exec",
        ),
        "_quiet_runner": attr.label(
            doc = "The quiet runner script.",
            default = Label("//rules:quiet_runner"),
            executable = True,
            cfg = "exec",
        ),
    },
    doc = "Creates a pre-migrated postgres database for use in tests",
)
