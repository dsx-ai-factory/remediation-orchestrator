#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

stats="$BUILD_WORKSPACE_DIRECTORY/out/bin/sdk/staticfiles/bundle-report-dist/stats.html"

if [[ ! -f "$stats" ]]; then
	echo "stats.html not found. Run 'bazel run //sdk/staticfiles:show-bundle-report' first." >&2
	exit 1
fi

echo "Opening bundle visualizer report..."
open "$stats"
