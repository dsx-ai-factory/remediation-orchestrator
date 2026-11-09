# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Callers must stop the workload and prevent concurrent path or mount changes.
# The mount-table snapshot and path checks are not atomic with later filesystem
# operations, so they do not protect against concurrent mutation.

# Device numbers and stat mount roots do not identify same-device bind mounts.
load_mount_table() {
	local table line separator index encoded remainder decoded
	local -a fields
	mount_targets=()
	table="$(cat /proc/self/mountinfo)" || return 74
	[[ -n "$table" ]] || return 74
	local root_seen=false
	while IFS= read -r line; do
		IFS=" " read -r -a fields <<<"$line"
		((${#fields[@]} >= 10)) || return 74
		[[ "${fields[0]}" =~ ^[0-9]+$ && "${fields[1]}" =~ ^[0-9]+$ && "${fields[2]}" =~ ^[0-9]+:[0-9]+$ ]] || return 74
		separator=6
		while [[ "${fields[separator]}" != - ]]; do
			[[ "${fields[separator]}" =~ ^[a-zA-Z0-9_]+(:[^[:space:]]+)?$ ]] || return 74
			((separator += 1))
			((separator < ${#fields[@]})) || return 74
		done
		((separator + 4 == ${#fields[@]})) || return 74
		for encoded in "${fields[@]}"; do
			[[ "$encoded" != *[[:space:]]* ]] || return 74
		done
		for index in 3 4; do
			encoded="${fields[index]}"
			[[ "$encoded" == /* && "$encoded" != *[[:space:]]* ]] || return 74
			remainder="${encoded//\\040/}"
			remainder="${remainder//\\011/}"
			remainder="${remainder//\\012/}"
			remainder="${remainder//\\134/}"
			[[ "$remainder" != *\\* ]] || return 74
		done
		decoded="${fields[4]//\\040/ }"
		decoded="${decoded//\\011/$'\t'}"
		decoded="${decoded//\\012/$'\n'}"
		decoded="${decoded//\\134/\\}"
		mount_targets+=("$decoded")
		if [[ "$decoded" == / ]]; then root_seen=true; fi
	done <<<"$table"
	[[ "$root_seen" == true ]] || return 74
}

reject_mountpoint() {
	local canonical target parent
	[[ -e "$1" && ! -L "$1" ]] || return 74
	if [[ "$1" == / ]]; then
		canonical=/
	else
		parent="${1%/*}"
		canonical="$(cd -P -- "${parent:-/}" && printf "%s/" "${PWD%/}")" || return 74
		canonical+="${1##*/}"
	fi
	for target in "${mount_targets[@]}"; do
		[[ "$canonical" != "$target" ]] || return 73
	done
}

load_mount_table
