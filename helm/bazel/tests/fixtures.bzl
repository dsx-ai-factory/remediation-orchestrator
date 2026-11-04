# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""A small container image OCI layout for the bundle tests, written by image_fixture.py."""

def _nro_test_image_impl(ctx):
    layout = ctx.actions.declare_directory(ctx.label.name)

    # Exercise the image rule's runfiles closure, not only self-contained trees.
    linked_blob = ctx.actions.declare_file(ctx.label.name + ".layer") if ctx.attr.index else None
    args = ctx.actions.args()
    args.add("--layout", layout.path)
    if ctx.attr.index:
        args.add("--index")
        args.add("--linked-blob", linked_blob)
    ctx.actions.run(
        executable = ctx.executable._writer,
        arguments = [args],
        outputs = [layout] + ([linked_blob] if linked_blob else []),
        use_default_shell_env = True,
        mnemonic = "NroTestImage",
    )
    return [DefaultInfo(
        files = depset([layout]),
        runfiles = ctx.runfiles(files = [linked_blob] if linked_blob else []),
    )]

nro_test_image = rule(
    implementation = _nro_test_image_impl,
    doc = "An OCI image layout: a linux/amd64 image manifest, or with index a two-platform image index.",
    attrs = {
        "index": attr.bool(),
        "_writer": attr.label(
            default = Label(":image_fixture"),
            executable = True,
            cfg = "exec",
        ),
    },
)
