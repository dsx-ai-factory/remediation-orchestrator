#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
export LC_ALL=C

# Do not attribute even a positive observation to the wrong host or scope.
host=$(hostname)
if [[ "$host" != "$1" ]]; then
	echo hostname_mismatch
	exit 1
fi
root=/sys/fs/cgroup
magic=$(stat -f -c %t "$root")
if [[ "$magic" != 63677270 ]]; then
	echo unsupported_cgroup
	exit 1
fi

unverified() {
	echo scope_unverified
	exit 1
}

# A manually started slurmd moves into a child of the scope it gives to
# slurmstepd. An arbitrary directory with the same name can be left over.
slurmd_scope() {
	local pid proc start raw path mount dir base magic inode
	if command -v pgrep >/dev/null; then
		pid=$(pgrep -x slurmd) || return 1
	else
		pid=$(pidof slurmd) || return 1
	fi
	[[ $pid =~ ^[1-9][0-9]*$ ]] || return 1
	proc=/proc/$pid
	[[ $(<"$proc/comm") == slurmd ]] || return 1
	awk '
        $1 == "Uid:" { root = ($2 == "0" && $3 == "0") }
        $1 == "State:" { live = ($2 ~ /^[RSDI]$/) }
        END { exit !(root && live) }
    ' "$proc/status" || return 1
	start=$(awk -v pid="$pid" '$1 == pid && $2 == "(slurmd)" { print $22 }' "$proc/stat") || return 1
	[[ $start =~ ^[0-9]+$ ]] || return 1

	# In a cgroup namespace the mount can expose only a subtree of the
	# unified hierarchy. Strip its root only at a path component boundary.
	raw=$(awk 'NR == 1 { print } END { if (NR != 1) exit 1 }' "$proc/cgroup") || return 1
	[[ $raw == 0::/* ]] || return 1
	path=${raw#0::}
	[[ $path =~ ^(/[a-zA-Z0-9_.:@-]+)+$ && $path != */../* && $path != */./* ]] || return 1
	mount=$(awk '
        $5 == "/sys/fs/cgroup" { count++; if ($(NF-2) == "cgroup2") print $4 }
        END { if (count != 1) exit 1 }
    ' /proc/self/mountinfo) || return 1
	if [[ $mount != / ]]; then
		[[ $mount == /* && $path == "$mount/"* ]] || return 1
		path=${path#"$mount"}
	fi
	[[ $path == */system.slice/slurmstepd.scope/slurmd ]] || return 1
	dir=$root$path
	[[ $(cd -P -- "$dir" && pwd -P) == "$dir" ]] || return 1
	magic=$(stat -f -c %t "$dir") || return 1
	[[ $magic == 63677270 ]] || return 1
	awk -v pid="$pid" '$1 == pid { found = 1 } END { exit !found }' "$dir/cgroup.procs" || return 1

	scope=${dir%/slurmd}
	base=${scope%/system.slice/slurmstepd.scope}
	[[ ! -e "$base/(null)" && ! -L "$base/(null)" && ! -e "$root/(null)" && ! -L "$root/(null)" ]] || return 1
	inode=$(stat -c '%d:%i' "$scope") || return 1
	[[ $inode =~ ^[0-9]+:[0-9]+$ ]] || return 1
	identity="$pid:$start:$inode:$mount:$raw"
}

scope_candidates() {
	[[ -d $1 && ! -L $1 ]] || return 1
	find "$1" -mindepth 1 -maxdepth 1 -name '*slurmstepd.scope' -print
}

resolve_scope() {
	local slice=$root/system.slice matches=
	identity=
	if [[ -e $slice || -L $slice ]]; then
		matches=$(scope_candidates "$slice") || return 1
	fi
	if [[ -n $matches ]]; then
		scope=$slice/slurmstepd.scope
	else
		slurmd_scope || return 1
		matches=$(scope_candidates "${scope%/*}") || return 1
	fi
	[[ "$matches" == "$scope" && -d "$scope" && ! -L "$scope" ]]
}

# An unreadable directory and an empty directory can produce the same
# shell glob. Propagate find failures through pipefail instead.
directories() {
	find "$1" -mindepth 1 -maxdepth 1 \( -type d -o -type l \) -print0
}

resolve_scope || unverified
before=$identity
echo v2
directories "$scope" | while IFS= read -r -d '' job; do
	# The system helper and a manually started slurmd can outlive all jobs.
	if [[ "$job" == "$scope/system" || "$job" == "$scope/slurmd" ]]; then
		[[ ! -L "$job" && -d "$job" ]] || echo incomplete
		continue
	fi
	if [[ -L "$job" || ! ${job##*/} =~ ^job_[0-9]+$ ]]; then
		echo incomplete
		continue
	fi
	directories "$job" | {
		seen=false
		while IFS= read -r -d '' step; do
			seen=true
			events=$step/user/cgroup.events
			if [[ -L "$step" || ! ${step##*/} =~ ^step_[a-zA-Z0-9+]+$ || -L "$step/user" || ! -f "$events" || -L "$events" ]]; then
				echo incomplete
				continue
			fi
			# The step manager lives in a sibling subtree. Only user
			# population includes the task descendants we are inspecting.
			if populated=$(awk '
                $1 == "populated" {
                    if (NF != 2 || $2 !~ /^[01]$/) bad = 1
                    value = $2
                    seen++
                }
                END { if (bad || seen != 1) exit 1; print value }
            ' "$events"); then
				printf '%s %s %s\n' "${job##*/job_}" "${step##*/step_}" "$populated"
			else
				echo incomplete
			fi
		done
		# A job can disappear during teardown. A failed or empty listing
		# rules out CLEAR, but a later job can still prove BUSY.
		[[ "$seen" == true ]]
	} || echo incomplete
done
if [[ -n $before ]]; then
	# A restart, migration or scope replacement invalidates an empty scan.
	resolve_scope || unverified
	[[ "$identity" == "$before" ]] || unverified
	echo slurmd_verified
else
	echo done
fi
