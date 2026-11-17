# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Kills the exec commands carrying the given attempt tags.
# Usage: /bin/sh -c <this script> sh <keep_descendants_alive> <grace_seconds> <pid_env_name> <tag>...
#
# How an attempt's processes read in /proc (environ is frozen at exec, so the
# wrapper's own export is visible only to processes started after it):
#   wrapper: tag in cmdline, no tag in environ
#   command: tag in environ, <pid_env_name> equals its own pid
#   child:   tag in environ, <pid_env_name> names a different pid
#
# The scan reads only /proc, so nothing touches a filesystem in the pod. Tags are
# hex from a hash, so unquoted expansion below is safe. A missing sleep only
# shortens the TERM grace, so it is not preflighted.
#
# This script's own command line carries the marker nro-exec-killer, which is
# how concurrent killers skip each other.
keep=$1
grace=$2
pidvar=$3
shift 3
[ "$#" -eq 0 ] && exit 0

# Only the keep branch splits environ with tr, so a grep-only image keeps the default kill.
tools=grep
[ "$keep" = "true" ] && tools="grep tr"
for tool in $tools; do
	command -v "$tool" >/dev/null 2>&1 || {
		echo "cannot kill the exec command: the container image has no $tool" >&2
		exit 3
	}
done
patterns=
for t in "$@"; do patterns="$patterns -e $t"; done

# tagged: the pid has a tag in its environment or command line. The /proc/nro-exec-killer
# operand is a file that never exists; it only puts the killer marker in this grep's own
# command line, so another kill running at the same time skips it. -s silences the error.
tagged() {
	grep -q -s -F $patterns "/proc/$1/environ" "/proc/$1/cmdline" /proc/nro-exec-killer 2>/dev/null
}

# collect: every tagged pid, skipping this shell and other killers.
collect() {
	for d in /proc/[0-9]*; do
		p=${d#/proc/}
		[ "$p" = "$$" ] && continue
		grep -q -s -F nro-exec-killer "$d/cmdline" 2>/dev/null && continue
		tagged "$p" && printf '%s ' "$p"
	done
}

# The scan runs twice: a launch already handed to the container runtime can surface
# moments after the first pass.
pids=$(collect)
sleep 1
for p in $(collect); do
	case " $pids " in *" $p "*) ;; *) pids="$pids $p" ;; esac
done
[ -z "$pids" ] && exit 0

# read_stat: state, ppid, and pgrp for a pid. The split happens after the last ')'
# because the comm field may contain spaces and parentheses.
read_stat() {
	st_state=
	st_ppid=
	st_pgrp=
	{ read -r s <"/proc/$1/stat"; } 2>/dev/null || return 1
	s=${s##*) }
	set -- $s
	st_state=$1
	st_ppid=$2
	st_pgrp=$3
}

# gone: dead, including an unreaped zombie, which still answers signal probes.
gone() {
	read_stat "$1" || return 0
	case "$st_state" in Z | X) return 0 ;; esac
	return 1
}

matched() {
	case " $pids " in *" $1 "*) return 0 ;; esac
	return 1
}

targets=
add_target() { case " $targets " in *" $1 "*) ;; *) targets="$targets $1" ;; esac }
for p in $pids; do
	read_stat "$p" || continue
	if [ "$keep" = "true" ]; then
		# Keep mode targets the wrapper and the command only (see the header table).
		# Group and parent checks cannot stand in: a detached run is also a tagged
		# group leader, and after the wrapper dies both reparent to pid 1. The pid
		# check compares whole lines (tr splits, grep -x), so 12 never matches 123.
		# An unreadable environment is skipped; the killer-marker operand keeps this
		# grep off another kill's scan.
		[ -r "/proc/$p/environ" ] || continue
		if ! grep -q -s -F $patterns "/proc/$p/environ" /proc/nro-exec-killer 2>/dev/null; then
			add_target "$p"
		elif tr '\0' '\n' <"/proc/$p/environ" 2>/dev/null | grep -q -x -F "$pidvar=$p"; then
			add_target "$p"
		fi
		continue
	fi
	g=$st_pgrp
	case "$g" in '' | *[!0-9]* | 0 | 1)
		add_target "$p"
		continue
		;;
	esac
	# A group is killed as a group only when its leader is itself a match (our setsid
	# leader). A dead leader proves nothing about the other members, and its pgid can be
	# an unrelated reused pid, so a match in such a group is signalled alone. Our tagged
	# descendants in it are matches themselves; only one that wiped its own environ is
	# missed.
	if matched "$g"; then
		add_target "-$g"
	else
		add_target "$p"
	fi
done

# targeted: the pid is named directly or its group is. alive probes only targeted
# matches, since spared descendants stay alive by design.
targeted() {
	case " $targets " in *" $1 "*) return 0 ;; esac
	read_stat "$1" || return 1
	case " $targets " in *" -$st_pgrp "*) return 0 ;; esac
	return 1
}

alive() {
	for p in $pids; do
		gone "$p" && continue
		targeted "$p" && return 0
	done
	return 1
}

# TERM first so the command can shut down cleanly. The signal comes before the operand
# because dash and busybox reject -- ahead of a negative group operand.
for t in $targets; do kill -TERM "$t" 2>/dev/null; done
waited=0
while [ "$waited" -lt "$grace" ] && alive; do
	sleep 1
	waited=$((waited + 1))
done
if alive; then
	for t in $targets; do kill -9 "$t" 2>/dev/null; done
	sleep 1
fi
if alive; then
	survivors=
	for p in $pids; do
		gone "$p" && continue
		targeted "$p" && survivors="$survivors $p"
	done
	echo "kill did not land for:$survivors" >&2
	exit 1
fi
exit 0
