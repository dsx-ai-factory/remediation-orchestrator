# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

session_verified=false
session_members=''
session_checkpoint="$management_directory/cancel.session"

# Keep case parsing outside command substitutions for older Bash versions.
validate_signal_id() {
	case "$1" in '' | *[!0-9]* | 0 | 1) return 2 ;; esac
}

# Emit a stable identity only for a live member of this invocation's session.
read_session_member() {
	member_pid=$1
	member_info=$(ps -o pgid=,sess=,stat= -p "$member_pid" 2>/dev/null) || return 1
	set -- $member_info
	[ "$#" -eq 3 ] || return 2
	case "$3" in Z*) return 1 ;; esac
	[ "$2" = "$expected_session" ] || return 2
	member_group=$1
	member_started=$(read_process_started "$member_pid") || {
		ps -p "$member_pid" >/dev/null 2>&1 && return 2
		return 1
	}
	printf '%s|%s|%s\n' "$member_pid" "$member_group" "$member_started"
}

checkpoint_file_identity() {
	stat -c '%d:%i:%f' "$@" 2>/dev/null || stat -f '%d:%i:%p' "$@"
}

# A retry can recover ownership from a member verified before an earlier signal.
restore_session_checkpoint() {
	[ -f "$session_checkpoint" ] && [ ! -L "$session_checkpoint" ] || return 2
	# Pin one file before reading. lstat must match the regular open descriptor,
	# so a symlink swap cannot supply a different header or member list.
	checkpoint_snapshot=$(
		exec 3<"$session_checkpoint" || exit 2
		[ -f /dev/fd/3 ] || exit 2
		checkpoint_path_identity=$(checkpoint_file_identity "$session_checkpoint") || exit 2
		checkpoint_open_identity=$(checkpoint_file_identity -L /dev/fd/3) || exit 2
		[ "$checkpoint_path_identity" = "$checkpoint_open_identity" ] || exit 2
		cat <&3
	) || return 2
	checkpoint_identity=$(printf '%s\n' "$checkpoint_snapshot" | sed -n '1p') || return 2
	[ "$checkpoint_identity" = "$identity_pid|$expected_session|$expected_started" ] || return 2
	saved_members=$(printf '%s\n' "$checkpoint_snapshot" | sed '1d') || return 2
	restored_members=$(printf '%s\n' "$saved_members" | while IFS='|' read -r saved_pid saved_group saved_started; do
		validate_signal_id "$saved_pid" || exit 2
		current=$(read_session_member "$saved_pid")
		member_status=$?
		[ "$member_status" -ne 1 ] || continue
		[ "$member_status" -eq 0 ] && [ "${current##*|}" = "$saved_started" ] || exit 2
		printf '%s\n' "$current"
	done) || return 2
	if [ -n "$restored_members" ]; then
		session_members=$restored_members
		session_verified=true
	fi
}

save_session_checkpoint() {
	checkpoint_tmp="$management_directory/.cancel.session.$$"
	if ! (
		umask 0077
		printf '%s\n' "$identity_pid|$expected_session|$expected_started" "$session_members" >"$checkpoint_tmp"
	) ||
		! mv -f "$checkpoint_tmp" "$session_checkpoint"; then
		rm -f "$checkpoint_tmp"
		return 2
	fi
}

probe_session() {
	# A shared login session must never become a cancellation target.
	[ "$expected_session" = "$pid" ] && [ "$pid" -gt 1 ] || return 2
	if ps -p "$pid" >/dev/null 2>&1; then
		leader_session=$(ps -o sess= -p "$pid" 2>/dev/null | tr -d ' ')
		if leader_started=$(read_process_started "$pid") &&
			[ "$leader_session" = "$expected_session" ] && [ "$leader_started" = "$expected_started" ]; then
			session_verified=true
		elif ps -p "$pid" >/dev/null 2>&1; then
			return 2
		fi
	fi
	if [ "$session_verified" = false ] && [ -e "$session_checkpoint" ]; then
		restore_session_checkpoint || return 2
	fi
	session_processes=$(ps -eo pid=,pgid=,sess=,stat=) || return 2
	candidates=$(printf '%s\n' "$session_processes" | awk -v session="$expected_session" '$3 == session && $4 !~ /^Z/ {print $1}')
	next_members=$(printf '%s\n' "$candidates" | while read -r candidate; do
		[ -n "$candidate" ] || continue
		identity=$(read_session_member "$candidate")
		member_status=$?
		[ "$member_status" -ne 1 ] || continue
		[ "$member_status" -eq 0 ] || exit 2
		old_identity=$(printf '%s\n' "$session_members" | awk -F '|' -v member="$candidate" '$1 == member {print}')
		if [ -n "$old_identity" ] && [ "${identity##*|}" != "${old_identity##*|}" ]; then
			exit 2
		fi
		printf '%s\n' "$identity"
	done) || return 2
	session_members=$next_members
	[ -n "$session_members" ] || return 1
	# Once verified, surviving members keep the session alive after its leader exits.
	[ "$session_verified" = true ] || return 2
	save_session_checkpoint || return 2
	return 0
}

signal_target() {
	requested_signal=$1
	groups=$(printf '%s\n' "$session_members" | awk -F '|' 'NF == 3 && !seen[$2]++ {print $2}')
	for group in $groups; do
		validate_signal_id "$group" || return 2
		group_members=$(printf '%s\n' "$session_members" | awk -F '|' -v group="$group" '$2 == group {print $1}')
		for member in $group_members; do
			current=$(read_session_member "$member")
			member_status=$?
			[ "$member_status" -ne 1 ] || continue
			[ "$member_status" -eq 0 ] || return 2
			previous=$(printf '%s\n' "$session_members" | awk -F '|' -v member="$member" '$1 == member {print}')
			[ "${current##*|}" = "${previous##*|}" ] || return 2
			# A member may move to another group within this same owned session.
			[ "$current" = "$previous" ] || continue
			kill -"$requested_signal" -- "-$group" 2>/dev/null || true
			break
		done
	done
}
