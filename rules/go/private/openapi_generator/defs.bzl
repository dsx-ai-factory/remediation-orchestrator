# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Rule for generating Go code from OpenAPI specifications using quiet_runner."""

load("@rules_go//go:def.bzl", "go_context")

def _go_openapi_library_impl(ctx):
    """Implementation of go_openapi_library rule."""
    go = go_context(ctx)

    gen_dir = ctx.actions.declare_directory(ctx.label.name + "_generated")

    api_file = ctx.actions.declare_file(ctx.label.name + "_api.go")

    wrapper_script = ctx.actions.declare_file("{}_wrapper.sh".format(ctx.label.name))

    package_name = ctx.attr.package_name
    if not package_name:
        package_name = ctx.attr.importpath.split("/")[-1]

    wrapper_content = """#!/bin/bash
set -euo pipefail

# Run OpenAPI generator directly to output directory
"{generator}" generate \\
    -i "{spec}" \\
    -g go \\
    -o "{output_dir}" \\
    --package-name {package_name} \\
    --additional-properties=generateApiTests=false \\
    --additional-properties=generateGoApplicationTests=false \\
    --additional-properties=generateModelTests=false \\
    --additional-properties=hideGenerationTimestamp=true \\
    --additional-properties=structPrefix=true \\
    --additional-properties=withGoCodegenComment=true \\
    {extra_args}

"{concat_tool}" -dir "{output_dir}" -output "{api_file}"

echo "Code generation and concatenation complete!"
""".format(
        generator = ctx.executable._generator.path,  # Changed from ctx.files._generator[0].path
        spec = ctx.files.spec[0].path,
        output_dir = gen_dir.path,
        api_file = api_file.path,
        package_name = package_name,
        concat_tool = ctx.executable._concat.path,
        extra_args = " ".join([
            "--additional-properties={}={}".format(key, value)
            for key, value in sorted(ctx.attr.additional_properties.items())
        ] + [
            "--model-name-mappings={}={}".format(key, value)
            for key, value in sorted(ctx.attr.model_name_mappings.items())
        ]),
    )

    ctx.actions.write(
        output = wrapper_script,
        content = wrapper_content,
        is_executable = True,
    )

    quiet_runner = ctx.files._quiet_runner[0]
    stdout_file = ctx.actions.declare_file("{}.stdout".format(ctx.label.name))
    stderr_file = ctx.actions.declare_file("{}.stderr".format(ctx.label.name))

    ctx.actions.run(
        inputs = ctx.files.spec,  # Removed ctx.files._generator since it'll be in tools
        outputs = [gen_dir, api_file, stdout_file, stderr_file],
        executable = quiet_runner,
        arguments = [
            stdout_file.path,
            stderr_file.path,
            wrapper_script.path,
        ],
        tools = [wrapper_script, ctx.executable._concat, ctx.executable._generator],  # Added _generator
        mnemonic = "OpenAPIGoGen",
        progress_message = "Generating Go code from %s" % ctx.files.spec[0].short_path,
    )

    return [
        DefaultInfo(
            files = depset([api_file]),
        ),
        OutputGroupInfo(
            go_generated_srcs = [api_file],
            all_files = depset([gen_dir, api_file]),
        ),
    ]

go_openapi_library = rule(
    implementation = _go_openapi_library_impl,
    attrs = {
        "spec": attr.label(
            doc = "OpenAPI specification file",
            allow_single_file = True,
            mandatory = True,
        ),
        "importpath": attr.string(
            doc = "Go import path for the generated library",
            mandatory = True,
        ),
        "package_name": attr.string(
            doc = "Go package name for generated code (defaults to last segment of importpath)",
            mandatory = False,
        ),
        "deps": attr.label_list(
            doc = "Go dependencies",
            default = [],
        ),
        "additional_properties": attr.string_dict(
            doc = "Additional properties to pass to the OpenAPI generator",
            default = {},
        ),
        "model_name_mappings": attr.string_dict(
            doc = "Model names to remap before generating code",
            default = {},
        ),
        "_generator": attr.label(
            default = "//tools/openapi-generator-cli",
            executable = True,
            cfg = "exec",
        ),
        "_quiet_runner": attr.label(
            default = "//rules:quiet_runner",
            allow_files = True,
            executable = True,
            cfg = "exec",
        ),
        "_concat": attr.label(
            default = "//rules/go/private/openapi_generator/cmd/concat",
            executable = True,
            cfg = "exec",
        ),
        "_go_context_data": attr.label(
            default = "@rules_go//:go_context_data",
        ),
    },
    toolchains = ["@rules_go//go:toolchain"],
)
