# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

load("@rules_go//go:def.bzl", _go_binary = "go_binary", _go_test = "go_test")
load("//rules/go/private:data_binaries.bzl", _data_binaries_tar = "data_binaries_tar")
load("//rules/go/private/openapi_generator:defs.bzl", _go_openapi_library = "go_openapi_library")
load("//rules/oci:defs.bzl", "DEFAULT_BASE_IMAGE", "DEFAULT_REGISTRY", "go_image")

def go_binary(
        name,
        oci = False,
        registry = DEFAULT_REGISTRY,
        base_image = DEFAULT_BASE_IMAGE,
        tars = [],
        repo_tags = None,
        push_to_registry = True,
        cgo = False,
        **kwargs):
    """Enhanced go_binary wrapper

    This wrapper adds the following features to the go_binary rule:
    - Adds version information to the binary using the x_defs attribute
    - If oci is True, it also creates an a few targets to help create an OCI image:
      - A tar file containing the binary
      - An OCI image target
      - A platform transition filegroup to create the image for the target platform - helpful for those on apple silicon
      - An oci_load target to load the image into the local container runtime, docker, podman, etc...
    Args:
        name: The name of the go_binary target.
        base_image: The base image to use for the OCI image.
        oci: A boolean indicating whether to create OCI image targets.
        registry: The registry to push the image to.
        tars: The layers to add to the image.
        repo_tags: Custom docker tags for local load. Defaults to ["name:latest"].
        push_to_registry: Whether to add oci-push tag to push target. Defaults to True.
        cgo: Build the OCI image on the cgo-enabled platform. Required when any
            dependency has cgo sources (e.g. the Zerobus SDK) — the default
            image platform transition disables cgo, which silently drops those
            sources and fails the compile with undefined symbols.
        **kwargs: Additional arguments passed to the go_binary rule.
    """

    _go_binary(
        name = name,
        x_defs = {
            "github.com/dsx-ai-factory/remediation-orchestrator/internal/version.Date": "{STABLE_DATE}",
            "github.com/dsx-ai-factory/remediation-orchestrator/internal/version.Revision": "{STABLE_GIT_COMMIT}",
            "github.com/dsx-ai-factory/remediation-orchestrator/internal/version.Version": "{STABLE_GIT_TAG}",
            "github.com/dsx-ai-factory/remediation-orchestrator/internal/version.CommitTimestamp": "{STABLE_GIT_COMMIT_TIMESTAMP}",
        },
        **kwargs
    )

    if oci:
        go_image(
            name = name,
            srcs = name,
            registry = registry,
            base_image = base_image,
            tars = tars,
            repo_tags = repo_tags,
            push_to_registry = push_to_registry,
            cgo = cgo,
            tags = ["no-cache"] + getattr(kwargs, "tags", []),
        )

def go_test(name, use_default_xunit_viewer = False, **kwargs):
    """Enhanced go_test wrapper with xunit-viewer integration.

    This wrapper automatically adds xunit-viewer for formatted test output.

    Args:
        name: The name of the go_test target.
        use_default_xunit_viewer: If True, skips custom xunit-viewer and uses default behavior.
             Useful for tests that spawn subprocesses whose output must be visible.
        **kwargs: Additional arguments passed to the go_test rule.
    """

    # The xunit-viewer attribute is supplied by a root-only rules_go patch.
    if use_default_xunit_viewer or Label("//:MODULE.bazel").repo_name:
        _go_test(
            name = name,
            **kwargs
        )
    else:
        _go_test(
            name = name,
            xunit_viewer = "//tools/xunit-viewer",
            **kwargs
        )

go_openapi_library = _go_openapi_library
data_binaries_tar = _data_binaries_tar
