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

# Step 1: Validate the complete target before any filesystem mutation.
run_directory="${MAESTRO_CONTAINER_RUN_DIRECTORY:?}"
if [[ "$run_directory" != /* || "$run_directory" == */ ]]; then
	exit 64
fi
run_name="${run_directory##*/}"
case "$run_name" in
run-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
*) exit 64 ;;
esac

container_name_prefix="${MAESTRO_CONTAINER_NAME_PREFIX:?}"
case "$container_name_prefix" in
maestro-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
*) exit 64 ;;
esac
attempt_count="${MAESTRO_CONTAINER_ATTEMPT_COUNT:?}"
case "$attempt_count" in
*[!0-9]*) exit 64 ;;
esac
if ((attempt_count < 1 || attempt_count > 100)); then
	exit 64
fi

# Step 2: Match cleanup privilege to the rootfs owner without broadening the
# validated deletion boundary below.
enroot_runtime=(enroot)
filesystem_runtime=(bash)
case "${MAESTRO_CONTAINER_RUN_AS_ROOT:?}" in
true)
	export ENROOT_ALLOW_SUPERUSER=y
	enroot_runtime=(sudo --non-interactive --preserve-env=ENROOT_ALLOW_SUPERUSER enroot)
	filesystem_runtime=(sudo --non-interactive bash)
	;;
false) ;;
*) exit 64 ;;
esac

# Step 3: Remove only the exact attempt rootfs names owned by this invocation.
# The whole loop is bounded so one damaged rootfs cannot block file cleanup.
timeout --signal=TERM --kill-after=10s 10s bash -c '
container_name_prefix="$1"
attempt_count="$2"
shift 2
enroot_runtime=("$@")
for ((attempt = 1; attempt <= attempt_count; attempt++)); do
	"${enroot_runtime[@]}" remove -f "${container_name_prefix}-attempt-${attempt}" </dev/null || true
done
' maestro-container-cleanup "$container_name_prefix" "$attempt_count" "${enroot_runtime[@]}" || true

if [[ ! -e "$run_directory" && ! -L "$run_directory" ]]; then
	exit 0
fi
if [[ -L "$run_directory" ]]; then
	rm -f -- "$run_directory"
	exit 0
fi

# Step 4: Require the helper root to remain owned by the invoking SSH user
# before granting the bounded child authority to traverse it.
file_uid() {
	stat -c '%u' "$1" 2>/dev/null || stat -f '%u' "$1"
}
caller_uid="$(id -u)"
if [[ "$(file_uid "$run_directory")" != "$caller_uid" ]]; then
	exit 73
fi

# Step 5: Restore traversal and remove the tree in one bounded privilege
# window. The static child never follows links or crosses a mounted filesystem.
timeout --signal=TERM --kill-after=10s 10s "${filesystem_runtime[@]}" -c '
set -euo pipefail
run_directory="$1"
caller_uid="$2"

file_uid() {
	stat -c "%u" "$1" 2>/dev/null || stat -f "%u" "$1"
}
directory_device() {
	stat -c "%d" "$1" 2>/dev/null || stat -f "%d" "$1"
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
if [[ ! -d "$run_directory" || -L "$run_directory" || "$(file_uid "$run_directory")" != "$caller_uid" ]]; then
	exit 73
fi
root_device="$(directory_device "$run_directory")"
directories=("$run_directory")
shopt -s dotglob nullglob
for ((index = 0; index < ${#directories[@]}; index++)); do
	directory="${directories[index]}"
	reject_mountpoint "$directory"
	chmod u+rwx "$directory"
	for child in "$directory"/*; do
		if [[ -d "$child" && ! -L "$child" ]]; then
			if [[ "$(directory_device "$child")" != "$root_device" ]]; then
				exit 73
			fi
			directories+=("$child")
		fi
	done
done

# Keep recursive removal from entering another mounted filesystem.
rm -rf --one-file-system -- "$run_directory"
' maestro-container-filesystem-cleanup "$run_directory" "$caller_uid"
