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

set -o pipefail -o nounset

if [ "$#" -lt 3 ]; then
	echo "Usage: $0 <stdout-file> <stderr-file> <command> [args...]" >&2
	exit 1
fi

STDOUT_FILE="$1"
STDERR_FILE="$2"
shift 2

"$@" >"$STDOUT_FILE" 2>"$STDERR_FILE"
STATUS=$?

if [ "$STATUS" -ne 0 ]; then
	echo "--- Command Failed ---" >&2
	echo "Status: $STATUS" >&2
	echo "Command: $*" >&2
	echo "--- STDOUT ---" >&2
	cat "$STDOUT_FILE" >&2
	echo "--- STDERR ---" >&2
	cat "$STDERR_FILE" >&2
	echo "--- End of Output ---" >&2
	exit "$STATUS"
fi
