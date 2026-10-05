#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

set -euo pipefail

# $1 = docs build output directory

site_dir="$1"
public_dir="$BUILD_WORKSPACE_DIRECTORY/public"

if [ -d "$public_dir" ]; then
	chmod -R u+w "$public_dir"
fi

mkdir -p "$public_dir"
cp -r "$site_dir"/* "$public_dir/"
echo "Copied site to $public_dir"
ls -la "$public_dir"
