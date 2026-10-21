# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Load necessary Bazel rules and macros.
load("@aspect_bazel_lib//lib:expand_template.bzl", "expand_template")
load("@aspect_bazel_lib//lib:transitions.bzl", "platform_transition_filegroup")
load("@rules_oci//oci:defs.bzl", "oci_image", "oci_image_index", "oci_load", "oci_push")
load("@rules_pkg//pkg:tar.bzl", "pkg_tar")
load("//rules/go/private:data_binaries.bzl", "data_binaries_tar")
load("//rules/oci:transition.bzl", "multi_arch")

# Default registry to push images to.
DEFAULT_REGISTRY = "localhost:5000"

# A Label, so images defined in other modules resolve it to this module's pull.
DEFAULT_BASE_IMAGE = Label("@ubuntu_noble")

def go_image(
        name,
        srcs,
        tars = [],
        base_image = DEFAULT_BASE_IMAGE,
        visibility = ["//visibility:public"],
        registry = DEFAULT_REGISTRY,
        tags = [],
        repo_tags = None,
        push_to_registry = True,
        push_repository = None,
        cgo = False):
    """Packages a go_binary into an OCI image.

    This function compiles the provided Go source files into a binary and packages it into an OCI image.
    It creates an application layer tarball, constructs the OCI image with the specified base image,
    and then processes it to support multiple architectures before pushing it to the specified registry.

    Args:
        name (str): The name of the image.
        srcs (list of str): The source files for the Go binary.
        tars (list of str): The layers to add to the image.
        base_image (str, optional): The base image to use for the OCI image. Defaults to "//validation/images/debian_curl".
        visibility (list of labels, optional): The visibility of the image targets. Defaults to ["//visibility:public"].
        registry (str, optional): The registry to push the image to. Defaults to REGISTRY.
        tags (list of str, optional): Additional tags to apply to the image. Defaults to [].
        repo_tags (list of str, optional): Custom docker tags for local load. Defaults to ["name:latest"].
        push_to_registry (bool, optional): Whether to add oci-push tag to push target. Defaults to True.
        push_repository (str, optional): The repository to push to under the registry. Defaults to the package path with "/" replaced by "_".
        cgo (bool, optional): Whether to enable CGO for cross-compilation. Defaults to False.
    """

    # Create a tarball containing the Go binary.
    app_layer = "{}.image.app_layer".format(name)
    pkg_tar(
        name = app_layer,
        srcs = [srcs],
        package_dir = "/bin",
    )

    # Collect data binaries from transitive dependencies
    data_layer = "{}.image.data_binaries_layer".format(name)
    data_binaries_tar(
        name = data_layer,
        target = srcs,
        package_dir = "/bin",
    )

    tars = tars + [app_layer, data_layer]

    # Build the OCI image using the app layer and base image.
    _image(name, tars, base_image, visibility, registry, tags, repo_tags, push_to_registry, push_repository, cgo = cgo)

def _image(name, tars, base_image, visibility, registry = DEFAULT_REGISTRY, tags = [], repo_tags = None, push_to_registry = True, push_repository = None, cgo = False):
    """Helper function to build, tag, and push the OCI image.

    This function constructs the OCI image with the specified base and application layers,
    applies platform transitions to support multiple architectures, generates stamped tags
    based on the git repository state, and pushes the final image to the specified registry.

    Args:
        name (str): The name of the image.
        tars (list of str): The layers to add to the image including the application.
        base_image (str): The base image to use for the OCI image.
        visibility (list of labels): The visibility of the image targets.
        registry (str, optional): The registry to push the image to. Defaults to REGISTRY.
        tags (list of str, optional): Additional tags to apply to the image. Defaults to [].
        repo_tags (list of str, optional): Custom docker tags for local load. Defaults to ["name:latest"].
        push_to_registry (bool, optional): Whether to add oci-push tag to push target. Defaults to True.
        push_repository (str, optional): The repository to push to under the registry. Defaults to the package path with "/" replaced by "_".
        cgo (bool, optional): Whether to enable CGO for cross-compilation. Defaults to False.
    """
    _common_tags = ["manual", "no-remote-cache"] + tags
    image = "{}.image.pre_transitioned_image".format(name)
    oci_image(
        name = image,
        base = base_image,
        tars = tars + [Label("//rules/oci:cacerts")],
        entrypoint = ["/bin/{}".format(name)],
        tags = ["manual", "no-remote-cache"] + tags,
        visibility = visibility,
    )

    # Apply platform transitions to build the image for multiple architectures.
    # NOTE(G3): This is utilized mainly by.. macos. This way if an image is built bazel will
    # transition the target to the correcct platform - i.e. linux for containers
    transitioned_image = "{}.image".format(name)
    if cgo:
        target_platform = select({
            "@platforms//cpu:arm64": "@rules_go//go/toolchain:linux_arm64_cgo",
            "@platforms//cpu:x86_64": "@rules_go//go/toolchain:linux_amd64_cgo",
        })
    else:
        target_platform = select({
            "@platforms//cpu:arm64": "@rules_go//go/toolchain:linux_arm64",
            "@platforms//cpu:x86_64": "@rules_go//go/toolchain:linux_amd64",
        })
    platform_transition_filegroup(
        name = transitioned_image,
        srcs = [image],
        target_platform = target_platform,
        visibility = visibility,
        tags = _common_tags,
    )

    # Load the OCI image locally, tagging it with the image name and 'latest'.
    local_load = "{}.image.local_load".format(name)
    oci_load(
        name = local_load,
        image = transitioned_image,
        repo_tags = repo_tags if repo_tags else ["{}:latest".format(name)],
        tags = _common_tags + ["no-remote", "oci-load"],
        visibility = visibility,
    )

    native.filegroup(
        name = "{}.image.tar".format(name),
        srcs = [local_load],
        output_group = "tarball",
        tags = _common_tags + ["oci-tarball"],
        visibility = visibility,
    )

    # Generate stamped tags using stable git variables.
    stamp_tags = "{}._stamped_tags".format(name)
    expand_template(
        name = stamp_tags,
        out = "{}.image._stamped.tags.txt".format(name),
        stamp_substitutions = {
            "0.0.0": "{{STABLE_GIT_TAG}}",
            "commit": "{{STABLE_GIT_COMMIT}}",
        },
        template = [
            "0.0.0",
            "commit",
        ],
        visibility = visibility,
    )

    # Create a multi-architecture OCI image using the transitioned image.
    # cgo targets transition to the *_cgo go-toolchain platforms here too: the
    # plain //platforms:linux_* build happened to compile cgo sources only
    # because the hermetic CC toolchain makes rules_go's pure="auto" pick cgo —
    # an accident of defaults, not a guarantee. The PUSHED image must enforce
    # the same constraint the local-load path does (review 0051a0cb).
    multi_arch_image = "{}.image.multi_arch".format(name)
    if cgo:
        multi_arch_platforms = [
            "@rules_go//go/toolchain:linux_arm64_cgo",
            "@rules_go//go/toolchain:linux_amd64_cgo",
        ]
    else:
        multi_arch_platforms = [
            Label("//platforms:linux_arm64"),
            Label("//platforms:linux_x86_64"),
        ]
    multi_arch(
        name = multi_arch_image,
        image = image,
        platforms = multi_arch_platforms,
        visibility = visibility,
        tags = _common_tags,
    )

    # Generate an OCI image index that includes the multi-architecture image.
    index_target = "{}.image.index".format(name)
    oci_image_index(
        name = index_target,
        images = [
            multi_arch_image,
        ],
        visibility = visibility,
        tags = _common_tags,
    )

    if not push_repository:
        push_repository = native.package_name().replace("/", "_")
    _push_tags = _common_tags
    if push_to_registry:
        _push_tags = _push_tags + ["oci-push"]

    # Push the OCI image index to the specified registry with the stamped tags.
    oci_push(
        name = "{}.image.push".format(name),
        image = index_target,
        remote_tags = stamp_tags,
        repository = "{}/{}".format(registry, push_repository),
        tags = _push_tags,
        visibility = visibility,
    )
