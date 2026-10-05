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

# Step 1: Require the generated run/log relationship and a caller-owned root.
run_directory="${MAESTRO_CONTAINER_RUN_DIRECTORY:?}"
log_directory="${MAESTRO_CONTAINER_LOG_DIRECTORY:?}"
if [[ "$run_directory" != /* || "$run_directory" == */ || "$log_directory" != "$run_directory/logs" ]]; then
	exit 64
fi
run_name="${run_directory##*/}"
case "$run_name" in
run-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
*) exit 64 ;;
esac
if [[ ! -d "$run_directory" || -L "$run_directory" || ! -d "$log_directory" || -L "$log_directory" ]]; then
	exit 73
fi

file_uid() {
	stat -c '%u' "$1" 2>/dev/null || stat -f '%u' "$1"
}
caller_uid="$(id -u)"
caller_gid="$(id -g)"
if [[ "$(file_uid "$run_directory")" != "$caller_uid" || "$(file_uid "$log_directory")" != "$caller_uid" ]]; then
	exit 73
fi

# Step 2: Traverse and hand off the stopped container's tree under one bounded
# privilege window. Symlinks are ignored and multi-linked files are rejected
# before any regular file metadata changes.
timeout --signal=TERM --kill-after=10s 10s \
	sudo --non-interactive bash -c '
set -euo pipefail
run_directory="$1"
log_directory="$2"
caller_uid="$3"
caller_gid="$4"
owner="${caller_uid}:${caller_gid}"

file_uid() {
	stat -c "%u" "$1" 2>/dev/null || stat -f "%u" "$1"
}
directory_device() {
	stat -c "%d" "$1" 2>/dev/null || stat -f "%d" "$1"
}
file_links() {
	stat -c "%h" "$1" 2>/dev/null || stat -f "%l" "$1"
}
reject_mountpoint() {
	local status
	if mountpoint -q -- "$1"; then
		return 73
	else
		status=$?
	fi
	if ((status != 1)); then
		return 74
	fi
	return 0
}

if [[ ! -d "$run_directory" || -L "$run_directory" || ! -d "$log_directory" || -L "$log_directory" ]]; then
	exit 73
fi
if [[ "$(file_uid "$run_directory")" != "$caller_uid" || "$(file_uid "$log_directory")" != "$caller_uid" ]]; then
	exit 73
fi

root_device="$(directory_device "$log_directory")"
directories=("$log_directory")
files=()
shopt -s dotglob nullglob
for ((index = 0; index < ${#directories[@]}; index++)); do
	directory="${directories[index]}"
	reject_mountpoint "$directory"
	if [[ "$(directory_device "$directory")" != "$root_device" ]]; then
		exit 73
	fi
	chown -h "$owner" "$directory"
	chmod u+rwx "$directory"
	for child in "$directory"/*; do
		if [[ -d "$child" && ! -L "$child" ]]; then
			directories+=("$child")
		elif [[ -f "$child" && ! -L "$child" ]]; then
			if [[ "$(directory_device "$child")" != "$root_device" || "$(file_links "$child")" != 1 ]]; then
				exit 73
			fi
			files+=("$child")
		fi
	done
done
for file in "${files[@]}"; do
	chown -h "$owner" "$file"
	chmod u+rw "$file"
done
' maestro-container-upload-handoff "$run_directory" "$log_directory" "$caller_uid" "$caller_gid"
