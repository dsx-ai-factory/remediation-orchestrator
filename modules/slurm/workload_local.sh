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
case "$magic" in
63677270) hierarchy=v2 ;;
1021994) hierarchy=v1 ;; # tmpfs; verify the freezer mount before using it.
*)
	echo unsupported_cgroup
	exit 1
	;;
esac

unverified() {
	echo scope_unverified
	exit 1
}

# A login can see the standard unit without seeing slurmd. Only an explicit
# no-match is different from a failed lookup or unverifiable process.
slurmd_location() {
	local pid proc start raw path mount dir magic status=0
	if command -v pgrep >/dev/null; then
		pid=$(pgrep -x slurmd) || status=$?
	elif command -v pidof >/dev/null; then
		pid=$(pidof slurmd) || status=$?
	else
		return 1
	fi
	if [[ $status == 1 && -z $pid ]]; then
		daemon_path=
		return 0
	fi
	[[ $status == 0 && $pid =~ ^[1-9][0-9]*$ ]] || return 1
	proc=/proc/$pid
	# Bash 5.2 can exit before reporting scope_unverified if the daemon
	# disappears during a $(<file) expansion. Let awk check both files.
	awk '
        FILENAME == ARGV[1] { daemon = (FNR == 1 && $0 == "slurmd"); next }
        $1 == "Uid:" { root = ($2 == "0" && $3 == "0") }
        $1 == "State:" { live = ($2 ~ /^[RSDI]$/) }
        END { exit !(daemon && root && live) }
    ' "$proc/comm" "$proc/status" || return 1
	start=$(awk -v pid="$pid" '$1 == pid && $2 == "(slurmd)" { print $22 }' "$proc/stat") || return 1
	[[ $start =~ ^[0-9]+$ ]] || return 1

	# In a cgroup namespace the mount can expose only a subtree of the
	# unified hierarchy. Strip its root only at a path component boundary.
	raw=$(awk 'NR == 1 { print } END { if (NR != 1) exit 1 }' "$proc/cgroup") || return 1
	[[ $raw == 0::/* ]] || return 1
	path=${raw#0::}
	[[ $path =~ ^(/[a-zA-Z0-9_.:@+-]+)+$ && $path != */../* && $path != */./* ]] || return 1
	# mountinfo has six fixed fields before the optional tags and dash.
	# Counting from the end misses mounts with an empty source.
	mount=$(awk '
        $5 == "/sys/fs/cgroup" {
            count++
            sep = 7
            while (sep < NF && $sep != "-") sep++
            if ($(sep+1) == "cgroup2") print $4
        }
        END { if (count != 1) exit 1 }
    ' /proc/self/mountinfo) || return 1
	if [[ $mount != / ]]; then
		[[ $mount == /* && $path == "$mount/"* ]] || return 1
		path=${path#"$mount"}
	fi
	dir=$root$path
	[[ $(cd -P -- "$dir" && pwd -P) == "$dir" ]] || return 1
	magic=$(stat -f -c %t "$dir") || return 1
	[[ $magic == 63677270 ]] || return 1
	awk -v pid="$pid" '$1 == pid { found = 1 } END { exit !found }' "$dir/cgroup.procs" || return 1
	daemon_path=$path
	daemon_identity="$pid:$start:$mount:$raw"
}

# A manually started slurmd moves into a child of the scope it gives to
# slurmstepd. An arbitrary directory with the same name can be left over.
slurmd_scope() {
	local base inode
	slurmd_location || return 1
	[[ $daemon_path == */system.slice/slurmstepd.scope/slurmd ]] || return 1
	scope=$root${daemon_path%/slurmd}
	base=${scope%/system.slice/slurmstepd.scope}
	# A conflict at either check rules out EMPTY, but the selected scope
	# can still prove BUSY even if the conflict predates the scan.
	if [[ -e "$base/(null)" || -L "$base/(null)" || -e "$root/(null)" || -L "$root/(null)" ]]; then
		null_conflict=true
	fi
	inode=$(stat -c '%d:%i' "$scope") || return 1
	[[ $inode =~ ^[0-9]+:[0-9]+$ ]] || return 1
	identity="$daemon_identity:$inode"
}

scope_candidates() {
	[[ -d $1 && ! -L $1 ]] || return 1
	find "$1" -mindepth 1 -maxdepth 1 -name '*slurmstepd.scope' -print
}

resolve_scope() {
	local slice=$root/system.slice matches= previous=${1-}
	identity=
	if [[ -e $slice || -L $slice ]]; then
		matches=$(scope_candidates "$slice") || return 1
	fi
	scope=$slice/slurmstepd.scope
	# Do not switch to a nested tree if the standard scope disappeared.
	if [[ -z $matches && $previous != "$scope" ]]; then
		slurmd_scope || return 1
		matches=$(scope_candidates "${scope%/*}") || return 1
	fi
	[[ "$matches" == "$scope" && -d "$scope" && ! -L "$scope" ]]
}

freezer_scope() {
	local freezer=$root/freezer namespaces matches
	scope=$freezer/slurm
	# A private PID namespace can hide tasks from cgroup.procs, and a
	# cgroup namespace can present a subtree as the root. Require Linux's
	# PID_NS_INIT_INO and CGROUP_NS_INIT_INO (linux/nsfs.h).
	namespaces=$(stat -Lc %i /proc/self/ns/pid /proc/self/ns/cgroup) || return 1
	[[ $namespaces == $'4026531836\n4026531835' ]] || return 1
	# Slurm autodetect checks the systemd mount on tmpfs. Hybrid setups
	# and additional mounts over the freezer tree are ambiguous.
	[[ $(stat -f -c %t "$root/systemd") == 27e0eb && $(stat -f -c %t "$scope") == 27e0eb ]] || return 1
	awk -v mount="/sys/fs/cgroup/freezer" '
        {
            sep = 7
            while (sep < NF && $sep != "-") sep++
            fs = $(sep+1)
        }
        fs == "cgroup2" || index($5, mount "/") == 1 { exit 1 }
        $5 == mount { mounts++ }
        fs == "cgroup" && $NF ~ /(^|,)freezer(,|$)/ {
            if ($4 != "/" || $5 != mount) exit 1
            freezer++
        }
        END { if (mounts != 1 || freezer != 1) exit 1 }
    ' /proc/self/mountinfo || return 1
	matches=$(find "$freezer" -mindepth 1 -maxdepth 1 -name 'slurm*' -print) || return 1
	[[ $matches == "$scope" && ! -L $scope && -f $scope/freezer.state && ! -L $scope/freezer.state ]] || return 1
	identity=$(stat -c '%d:%i' "$scope") || return 1
	[[ $identity =~ ^[0-9]+:[0-9]+$ ]]
}

# Slurm keeps the step manager in the job cgroup so freezing a step
# suspends only its tasks. Other processes outside a step are ambiguous.
freezer_procs() {
	local file=$1/cgroup.procs
	[[ -f $file && ! -L $file ]] || return 1
	awk -v level="$2" '
        $0 !~ /^[1-9][0-9]*$/ { exit 1 }
        level == "step" { next }
        level != "job" { exit 1 }
        {
            file = "/proc/" $0 "/comm"
            if ((getline name < file) != 1 || name != "slurmstepd") exit 1
            close(file)
        }
        END { if (level == "step") print (NR > 0 ? 1 : 0) }
    ' "$file"
}

# An unreadable directory and an empty directory can produce the same
# shell glob. Propagate find failures through pipefail instead.
directories() {
	find "$1" -mindepth 1 -maxdepth 1 \( -type d -o -type l \) -print0
}

step_population() {
	local step=$1 populated children events
	if [[ $hierarchy == v1 ]]; then
		populated=$(freezer_procs "$step" step) || return 1
		# Unlike v2 populated, cgroup.procs excludes descendants. Only
		# a leaf can prove absence, but a direct task still proves work.
		if [[ $populated == 0 ]]; then
			children=$(find "$step" -mindepth 1 -maxdepth 1 \( -type d -o -type l \) -print) || return 1
			[[ -z $children ]] || return 1
		fi
		echo "$populated"
		return
	fi

	# The step manager lives in a sibling subtree. Only user
	# population includes the task descendants we are inspecting.
	events=$step/user/cgroup.events
	[[ ! -L $step/user && -f $events && ! -L $events ]] || return 1
	awk '
        $1 == "populated" {
            if (NF != 2 || $2 !~ /^[01]$/) bad = 1
            value = $2
            seen++
        }
        END { if (bad || seen != 1) exit 1; print value }
    ' "$events"
}

scan_job() {
	local job=$1 step seen populated
	if [[ -L "$job" || ! ${job##*/} =~ ^job_[0-9]+$ ]]; then
		echo incomplete
		return
	fi
	if [[ $hierarchy == v1 ]]; then
		freezer_procs "$job" job || echo incomplete
	fi
	directories "$job" | {
		seen=false
		while IFS= read -r -d '' step; do
			seen=true
			if [[ ! -L $step && ${step##*/} =~ ^step_[a-zA-Z0-9+]+$ ]] && populated=$(step_population "$step"); then
				printf '%s %s %s\n' "${job##*/job_}" "${step##*/step_}" "$populated"
			else
				echo incomplete
			fi
		done
		# A job can disappear during teardown. A failed or empty listing
		# rules out EMPTY, but a later job can still prove BUSY.
		[[ "$seen" == true ]]
	} || echo incomplete
}

if [[ $hierarchy == v1 ]]; then
	freezer_scope || unverified
	before=$identity
	echo v1
	freezer_procs "$scope" root || echo incomplete
	directories "$scope" | while IFS= read -r -d '' user; do
		if [[ -L "$user" || ! ${user##*/} =~ ^uid_[0-9]+$ ]]; then
			echo incomplete
			continue
		fi
		freezer_procs "$user" user || echo incomplete
		directories "$user" | while IFS= read -r -d '' job; do
			scan_job "$job"
		done || echo incomplete
	done
	freezer_scope || unverified
	[[ $identity == "$before" ]] || unverified
	echo done
	exit 0
fi

null_conflict=false
resolve_scope || unverified
before=$identity
if [[ -z $before ]]; then
	# The unit can be recreated at the same path. A failed stat rules out
	# EMPTY, but the listing can still prove BUSY.
	systemd_id=$(stat -c '%d:%i' "$scope") || systemd_id=
fi
echo v2
directories "$scope" | while IFS= read -r -d '' job; do
	# The system helper and a manually started slurmd can outlive all jobs.
	if [[ "$job" == "$scope/system" || "$job" == "$scope/slurmd" ]]; then
		[[ ! -L "$job" && -d "$job" ]] || echo incomplete
		continue
	fi
	scan_job "$job"
done
# A competing scope can appear without changing the original inode.
resolve_scope "$scope" || unverified
[[ $identity == "$before" && $null_conflict == false ]] || unverified
if [[ -n $before ]]; then
	echo slurmd_verified
else
	# An active standard unit can be stale while slurmd uses a different
	# tree. Report the conflict after the rows so a live step still wins.
	[[ $systemd_id =~ ^[0-9]+:[0-9]+$ ]] || unverified
	slurmd_location || unverified
	case "$daemon_path" in
	"" | /system.slice/slurmstepd.scope/slurmd | /system.slice/slurmd.service | /system.slice/slurmd.service/slurmd) echo "done $systemd_id" ;;
	*) unverified ;;
	esac
fi
