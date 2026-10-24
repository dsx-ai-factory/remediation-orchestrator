#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Temporal prerequisites: a registered namespace and five Keyword attributes.
# Pinned to the BusyBox sh and Temporal CLI 1.9.0 in temporalio/admin-tools:1.32.0.
# Required: MODE (manage or verify), TEMPORAL_ADDRESS, TEMPORAL_NAMESPACE,
# NAMESPACE_RETENTION, TIMEOUT_SECONDS, INTERVAL_SECONDS and
# COMMAND_TIMEOUT_SECONDS; the Job sets them from the chart values.
# CLI TLS and API-key settings come from TEMPORAL_TLS* and TEMPORAL_API_KEY.
# TIMEOUT_SECONDS bounds starting work; one in-flight command may run beyond it.
set -eu
trap 'exit 143' TERM
: "${TEMPORAL_ADDRESS:?TEMPORAL_ADDRESS is required}" "${TEMPORAL_NAMESPACE:?TEMPORAL_NAMESPACE is required}" \
	"${NAMESPACE_RETENTION:?NAMESPACE_RETENTION is required}" "${TIMEOUT_SECONDS:?TIMEOUT_SECONDS is required}" \
	"${INTERVAL_SECONDS:?INTERVAL_SECONDS is required}" "${COMMAND_TIMEOUT_SECONDS:?COMMAND_TIMEOUT_SECONDS is required}"
case "${MODE:?MODE is required}" in manage | verify) ;; *)
	echo "MODE must be manage or verify, got '$MODE'" >&2
	exit 1
	;;
esac
ATTRIBUTES='CreatedBy ScriptWorkflowName Hostname ClusterID TenantUUID'
end=$(($(date +%s) + $TIMEOUT_SECONDS))

die() {
	printf '%s\n' "$*" >&2
	exit 1
}
cli() {
	[ "$(date +%s)" -lt "$end" ] || die "Time budget exhausted before $*"
	temporal --disable-config-file --color never --output json \
		--address "$TEMPORAL_ADDRESS" --namespace "$TEMPORAL_NAMESPACE" \
		--command-timeout "${COMMAND_TIMEOUT_SECONDS}s" --client-connect-timeout "${COMMAND_TIMEOUT_SECONDS}s" "$@"
}
timed_out() {
	die "Timed out during $1 for namespace $TEMPORAL_NAMESPACE at $TEMPORAL_ADDRESS; last error:
$2"
}
# Sleep at most the remaining budget. Once it is spent, report the failed
# command's output rather than the next command's budget error.
pause() {
	remaining=$((end - $(date +%s)))
	[ "$remaining" -gt 0 ] || timed_out "$1" "$2"
	delay=$INTERVAL_SECONDS
	[ "$delay" -le "$remaining" ] || delay=$remaining
	sleep "$delay"
	[ "$(date +%s)" -lt "$end" ] || timed_out "$1" "$2"
}
# The pinned CLI prints scalar enum fields one per line, in protobuf field order.
field() { printf '%s\n' "$1" | awk -F'"' -v k="$2" '$2==k {print $4; exit}'; }

if [ "$MODE" = manage ]; then
	until out=$(cli operator namespace create --retention "$NAMESPACE_RETENTION" 2>&1); do
		case $out in *"already exists"*) break ;; esac
		pause "namespace create" "$out"
	done
fi

until out=$(cli operator namespace describe 2>&1); do
	pause "namespace describe" "$out"
done
state=$(field "$out" state)
[ "$state" = NAMESPACE_STATE_REGISTERED ] ||
	die "Namespace $TEMPORAL_NAMESPACE has state '${state:-unknown}', expected NAMESPACE_STATE_REGISTERED"

if [ "$MODE" = manage ]; then
	set --
	for name in $ATTRIBUTES; do set -- "$@" --name "$name" --type Keyword; done
	# The pinned CLI preflights all requested names before adding the batch.
	until out=$(cli operator search-attribute create "$@" 2>&1); do
		case $out in *"has different type"*) die "$out" ;; esac
		pause "search-attribute create" "$out"
	done
fi

until out=$(cli operator search-attribute list 2>&1); do
	pause "search-attribute list" "$out"
done
for name in $ATTRIBUTES; do
	type=$(field "$out" "$name")
	[ "$type" = INDEXED_VALUE_TYPE_KEYWORD ] ||
		die "Search attribute $name has type '${type:-none}', expected Keyword ($MODE mode)"
done
echo "Namespace $TEMPORAL_NAMESPACE is registered with all five Keyword search attributes ($MODE)"
