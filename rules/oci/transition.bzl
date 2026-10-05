# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"a rule transitioning an oci_image to multiple platforms"

def _multiarch_transition(settings, attr):
    """Splits the build into multiple configurations for each specified platform.

    Args:
        settings: The build settings before the transition.
        attr: The attributes of the rule that uses this transition.

    Returns:
        A list of dictionaries, each mapping build setting names to new values for each platform.
    """
    return [
        {"//command_line_option:platforms": str(platform)}
        for platform in attr.platforms
    ]

# Defines a transition that changes the 'platforms' option to build for multiple platforms.
multiarch_transition = transition(
    implementation = _multiarch_transition,
    inputs = [],
    outputs = ["//command_line_option:platforms"],
)

def _impl(ctx):
    """Implementation function for the 'multi_arch' rule.

    Collects the files from the 'image' attribute and returns them as the default outputs.

    Args:
        ctx: The rule context.

    Returns:
        DefaultInfo with the files from the 'image' attribute.
    """
    return DefaultInfo(files = depset(ctx.files.image))

multi_arch = rule(
    implementation = _impl,
    doc = """A rule that builds an OCI image for multiple platforms.

    The 'multi_arch' rule applies a transition to the 'image' attribute, creating split configurations
    to build the image for each platform specified in the 'platforms' attribute.

    Attributes:
        image: The OCI image to be built for multiple platforms.
        platforms: A list of platform labels to build the image for.
    """,
    attrs = {
        "image": attr.label(cfg = multiarch_transition),
        "platforms": attr.label_list(),
        "_allowlist_function_transition": attr.label(
            default = "@bazel_tools//tools/allowlists/function_transition_allowlist",
        ),
    },
)
