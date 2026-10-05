# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Rules for minifying CSS files at build time."""

def _minify_css_impl(ctx):
    """Implementation of the minify_css rule."""

    src = ctx.file.src
    output = ctx.actions.declare_file(ctx.attr.out if ctx.attr.out else src.basename.replace(".css", ".min.css"))
    stdout = ctx.actions.declare_file(output.basename + ".out.log")
    stderr = ctx.actions.declare_file(output.basename + ".err.log")

    ctx.actions.run(
        inputs = [src],
        outputs = [output, stdout, stderr],
        executable = ctx.executable._quiet_runner,
        arguments = [
            stdout.path,
            stderr.path,
            ctx.executable._minifier.path,
            "-input",
            src.path,
            "-output",
            output.path,
            "-type",
            "css",
        ],
        tools = [ctx.executable._minifier],
        mnemonic = "MinifyCSS",
        progress_message = "Minifying CSS %s" % src.basename,
    )

    return [DefaultInfo(files = depset([output]))]

minify_css = rule(
    implementation = _minify_css_impl,
    attrs = {
        "src": attr.label(
            allow_single_file = [".css"],
            mandatory = True,
            doc = "Source CSS file to minify",
        ),
        "out": attr.string(
            doc = "Output filename (defaults to input with .min.css extension)",
        ),
        "_minifier": attr.label(
            default = "//internal/staticfiles/minify",
            executable = True,
            cfg = "exec",
            doc = "The minification tool binary",
        ),
        "_quiet_runner": attr.label(
            default = "//rules:quiet_runner",
            executable = True,
            cfg = "exec",
            doc = "The quiet runner script",
        ),
    },
    doc = "Minify a CSS file",
)
