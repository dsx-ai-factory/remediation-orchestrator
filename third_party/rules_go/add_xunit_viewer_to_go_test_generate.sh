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

set -xeuo pipefail

CURRENT_VERSION=v0.59.0
NEW_VERSION=v0.59.0
TEMP_DIR=/tmp/rules_go
SCRIPT_DIR=$(dirname $0)
# full path to the patch file
XUNIT_VIEWER_PATCH=$(realpath $SCRIPT_DIR/add_xunit_viewer_to_go_test.patch)
STRIP_XML_CHARS_PATCH=$(realpath $SCRIPT_DIR/strip_illegal_xml_chars.patch)
PATCHES=("$XUNIT_VIEWER_PATCH" "$STRIP_XML_CHARS_PATCH")

git clone https://github.com/bazelbuild/rules_go.git $TEMP_DIR
trap "rm -rf $TEMP_DIR" EXIT

pushd $TEMP_DIR
git checkout $CURRENT_VERSION

for patch in "${PATCHES[@]}"; do
	PATCH_NAME=$(basename "$patch")

	# Apply patch as its own commit so we can regenerate each one independently
	git apply "$patch"
	git add -A
	git commit -m "apply $PATCH_NAME"
done

# Rebase all patch commits onto the new version
set +e
git rebase --onto $NEW_VERSION $CURRENT_VERSION
if [ $? -ne 0 ]; then
	trap - EXIT
	echo "ERROR: rebase failed. Keeping $TEMP_DIR for inspection. Please resolve conflicts and run:"
	echo "  git -C $TEMP_DIR rebase --continue"
	echo "Then regenerate patches with:"
	for i in "${!PATCHES[@]}"; do
		echo "  git -C $TEMP_DIR diff HEAD~$((${#PATCHES[@]} - i))..HEAD~$((${#PATCHES[@]} - i - 1)) > ${PATCHES[$i]}"
	done
	exit 1
fi
set -e

# Regenerate each patch from its commit
NUM_PATCHES=${#PATCHES[@]}
for i in "${!PATCHES[@]}"; do
	git diff "HEAD~$((NUM_PATCHES - i))" "HEAD~$((NUM_PATCHES - i - 1))" >"${PATCHES[$i]}"
done

popd
