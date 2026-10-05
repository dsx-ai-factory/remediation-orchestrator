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

echo "=== Maestro Environment ==="
echo

echo "--- OS ---"
uname -srm
if [[ -f /etc/os-release ]]; then
	grep -E "^(NAME|VERSION)=" /etc/os-release
fi
echo

echo "--- Go ---"
if command -v go >/dev/null 2>&1; then
	go version
else
	echo "go: not found"
fi
echo

echo "--- Bazel ---"
if command -v bazelisk >/dev/null 2>&1; then
	echo "bazelisk $(bazelisk version 2>/dev/null | head -1)"
elif command -v bazel >/dev/null 2>&1; then
	bazel version 2>/dev/null | head -3
else
	echo "bazel/bazelisk: not found"
fi
echo

echo "--- Docker ---"
if command -v docker >/dev/null 2>&1; then
	docker version --format 'Client: {{.Client.Version}}  Server: {{.Server.Version}}' 2>/dev/null || docker --version
else
	echo "docker: not found"
fi
echo

echo "--- Git ---"
git --version
