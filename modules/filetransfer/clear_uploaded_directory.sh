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

IFS= read -r -d '' upload_directory < <(
	printf '%s' "$MAESTRO_UPLOAD_DIRECTORY_B64" | base64 -d
	printf '\0'
)
if [[ ! -d "$upload_directory" || -L "$upload_directory" ]]; then
	exit 2
fi

# Resolve lexical aliases before applying the independent node-side safety
# check. The NUL delimiter preserves valid trailing newlines.
if ! IFS= read -r -d '' logical_directory < <(
	cd -L -- "$upload_directory"
	printf '%s\0' "$PWD"
); then
	exit 2
fi
if [[ "$logical_directory" == "/" || "$logical_directory" == //* || "$logical_directory" != /*/* ]]; then
	exit 2
fi

# Resolve symlinks as a second safety check, while retaining the original path
# for traversal so cleanup follows the same symlink semantics as upload.
if ! IFS= read -r -d '' canonical_directory < <(
	cd -P -- "$upload_directory"
	printf '%s\0' "$PWD"
); then
	exit 2
fi
if [[ "$canonical_directory" == "/" || "$canonical_directory" == //* || "$canonical_directory" != /*/* ]]; then
	exit 2
fi
find "$upload_directory" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
