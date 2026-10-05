# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Rule for extracting .txz files into directories."""

def _extract_txz_impl(ctx):
    """Implementation of extract_txz rule.

    This rule extracts a .txz file into a directory at build time.
    """

    txz_file = ctx.file.src

    output_dir = ctx.actions.declare_directory(ctx.attr.name)

    ctx.actions.run_shell(
        inputs = [txz_file],
        outputs = [output_dir],
        command = """
            mkdir -p {output_dir}
            tar -xf {txz} -C {output_dir}
        """.format(
            output_dir = output_dir.path,
            txz = txz_file.path,
        ),
        mnemonic = "ExtractTxz",
        progress_message = "Extracting {} into directory".format(txz_file.basename),
    )

    return [DefaultInfo(files = depset([output_dir]))]

extract_txz = rule(
    implementation = _extract_txz_impl,
    attrs = {
        "src": attr.label(
            mandatory = True,
            allow_single_file = [".txz"],
            doc = "The .txz file to extract",
        ),
    },
    doc = "Extracts a .txz archive into a directory",
)
