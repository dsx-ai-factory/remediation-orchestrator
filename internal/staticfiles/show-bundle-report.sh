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

set -euo pipefail

stats="$BUILD_WORKSPACE_DIRECTORY/out/bin/internal/staticfiles/dist/stats.html"

if [[ ! -f "$stats" ]]; then
	echo "stats.html not found. Run 'bazel build //internal/staticfiles:frontend' first." >&2
	exit 1
fi

echo "Opening bundle visualizer report..."
open "$stats"
