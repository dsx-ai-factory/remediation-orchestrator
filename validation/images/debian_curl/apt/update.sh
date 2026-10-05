#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

set -eou pipefail

DEST_DIR="${BUILD_WORKSPACE_DIRECTORY}/validation/images/debian_curl/apt"
BZL_FILE="${DEST_DIR}/packages.bzl"

# Generate architecture-specific package manifests.
PREAMBLE='# DO NOT EDIT. Make changes to packages.yaml, and run
#
#    bazel run //validation/images/debian_curl/apt:update
#
# to regenerate this file.
'
# Generate packages.bzl
echo "$PREAMBLE" >${BZL_FILE}
echo "packages = [" >>${BZL_FILE}
xargs -I {} echo "  \"{}\"," <./validation/images/debian_curl/apt/pkgs.txt >>${BZL_FILE}
echo "]" >>${BZL_FILE}

# Generate package manifest files for each distro/arch combination
for distro in $DISTROS; do
	for arch in $ARCHS; do
		echo "$PREAMBLE" | cat - "./validation/images/debian_curl/apt/pkgs_${distro}_${arch}.yaml" >"${DEST_DIR}/packages_${distro}_${arch}.yaml"
	done
done

# Generate architecture-specific lock files.
cd $BUILD_WORKSPACE_DIRECTORY
for distro in $DISTROS; do
	for arch in $ARCHS; do
		bazel run "@debian_curl_index_${distro}_${arch}//:lock"
	done
done
