#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Operator-facing use: run this script in dry-run mode to inspect the configured
# destination and table scope without contacting external services. Use
# --execute only for an authorized live check; it contacts Temporal, PostgreSQL,
# and Databricks and triggers the complete snapshot schedule.
#
# Unlike snapshot_smoke_test_test.sh, this script uses real operator-provided
# configuration, credentials, and service endpoints. The companion _test.sh
# file is only a hermetic regression harness and is not a live verification tool.

# Live verification for the configured lakehouse snapshot schedule.
#
# This helper is deliberately dry-run by default. Executing it triggers the
# complete schedule_lakehouse_sync schedule, not an individual table. Read the
# residual risks in README.md before using --execute.

set -euo pipefail
{ set +x; } 2>/dev/null

SNAPSHOT_DATABRICKS_PAT="${DATABRICKS_PAT:-}"
export -n SNAPSHOT_DATABRICKS_PAT
unset DATABRICKS_PAT

without_pat() {
	env -u DATABRICKS_PAT -u SNAPSHOT_DATABRICKS_PAT "$@"
}

SCHEDULE_ID="schedule_lakehouse_sync"
CONFIG=""
NAMESPACE="${TEMPORAL_NAMESPACE:-default}"
ADDRESS="${TEMPORAL_ADDRESS:-localhost:7233}"
TIMEOUT=900
MODE=dry-run
ACKNOWLEDGEMENT=""
ASSUME_YES=false
IDEMPOTENCY=false
POLL_SECONDS="${SNAPSHOT_SMOKE_POLL_SECONDS:-2}"
MAX_POLLS="${SNAPSHOT_SMOKE_MAX_POLLS:-0}"

die() {
	printf 'ERROR: %s\n' "$*" >&2
	exit 2
}

usage() {
	without_pat cat <<'EOF'
Usage: snapshot_smoke_test.sh --config PATH [options]

The default is a local dry-run: parse configuration, display the exact target
and every configured table, then stop without contacting external services.

Options:
  --config PATH          Remediation Orchestrator TOML configuration file (required)
  --namespace NAME       Temporal namespace (default: $TEMPORAL_NAMESPACE or default)
  --address HOST:PORT    Temporal address (default: $TEMPORAL_ADDRESS or localhost:7233)
  --timeout SECONDS      Per-command and polling timeout (default: 900)
  --dry-run              Display scope without external service calls (default)
  --execute              Permit a live check after all safety gates pass
  --acknowledge TARGET   Must exactly equal the displayed catalog.schema
  --yes                  Skip the final interactive yes prompt
  --idempotency          Trigger and verify the whole schedule a second time
  -h, --help             Show this help

Environment:
  DATABRICKS_PAT         Required only with --execute; never read from TOML
  PGHOST/PGPORT/PGDATABASE/PGUSER and a libpq credential source select the
                         Remediation Orchestrator source database for --execute
EOF
}

while [[ $# -gt 0 ]]; do
	case "$1" in
	--config)
		[[ $# -ge 2 ]] || die "--config requires a path"
		CONFIG="$2"
		shift 2
		;;
	--namespace)
		[[ $# -ge 2 ]] || die "--namespace requires a value"
		NAMESPACE="$2"
		shift 2
		;;
	--address)
		[[ $# -ge 2 ]] || die "--address requires a value"
		ADDRESS="$2"
		shift 2
		;;
	--timeout)
		[[ $# -ge 2 ]] || die "--timeout requires seconds"
		TIMEOUT="$2"
		shift 2
		;;
	--dry-run)
		MODE=dry-run
		shift
		;;
	--execute)
		MODE=execute
		shift
		;;
	--acknowledge)
		[[ $# -ge 2 ]] || die "--acknowledge requires catalog.schema"
		ACKNOWLEDGEMENT="$2"
		shift 2
		;;
	--yes)
		ASSUME_YES=true
		shift
		;;
	--idempotency)
		IDEMPOTENCY=true
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*) die "unknown option: $1" ;;
	esac
done

[[ -n "$CONFIG" ]] || die "--config is required"
[[ "$TIMEOUT" =~ ^[1-9][0-9]*$ ]] || die "--timeout must be a positive integer"
[[ "$POLL_SECONDS" =~ ^[0-9]+$ ]] || die "SNAPSHOT_SMOKE_POLL_SECONDS must be a non-negative integer"
[[ "$MAX_POLLS" =~ ^[0-9]+$ ]] || die "SNAPSHOT_SMOKE_MAX_POLLS must be a non-negative integer"
[[ -f "$CONFIG" ]] || die "config file not found: $CONFIG"

require_command() {
	command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

require_command python3

declare -a CONFIG_VALUES=()
while IFS= read -r value; do
	CONFIG_VALUES[${#CONFIG_VALUES[@]}]="$value"
done < <(
	without_pat python3 - "$CONFIG" <<'PY'
import re
import sys

try:
    import tomllib
except ModuleNotFoundError:
    raise SystemExit("python3 3.11 or newer is required for tomllib")

with open(sys.argv[1], "rb") as stream:
    root = tomllib.load(stream)

try:
    cfg = root["modules"]["datainsight"]
except (KeyError, TypeError):
    raise SystemExit("missing [modules.datainsight] configuration")

keys = (
    "databricks_workspace_url",
    "databricks_http_path",
    "databricks_catalog",
    "databricks_schema",
)
values = []
for key in keys:
    value = cfg.get(key)
    if not isinstance(value, str) or not value:
        raise SystemExit(f"missing modules.datainsight.{key}")
    if "\n" in value or "\r" in value or "\t" in value:
        raise SystemExit(f"invalid control character in modules.datainsight.{key}")
    values.append(value)

if not values[0].startswith("https://"):
    raise SystemExit("databricks_workspace_url must use https")
if not re.fullmatch(r"[A-Za-z0-9_-]+", values[2]):
    raise SystemExit("databricks_catalog contains unsupported characters")
if not re.fullmatch(r"[A-Za-z0-9_-]+", values[3]):
    raise SystemExit("databricks_schema contains unsupported characters")

pat_source = cfg.get("databricks_pat", "")
literal_pat = bool(pat_source) and not (
    isinstance(pat_source, str)
    and (pat_source.startswith("{env:") or pat_source.startswith("{file:"))
)

for value in values:
    print(value)
print("literal" if literal_pat else "indirect")
PY
)

[[ "${#CONFIG_VALUES[@]}" -eq 5 ]] || die "failed to read Databricks configuration"
WORKSPACE_URL="${CONFIG_VALUES[0]%/}"
HTTP_PATH="${CONFIG_VALUES[1]}"
CATALOG="${CONFIG_VALUES[2]}"
SCHEMA="${CONFIG_VALUES[3]}"
PAT_SOURCE_KIND="${CONFIG_VALUES[4]}"
WAREHOUSE_ID="${HTTP_PATH##*/}"
[[ -n "$WAREHOUSE_ID" && "$WAREHOUSE_ID" != "$HTTP_PATH" ]] || die "databricks_http_path does not contain a warehouse ID"

declare -a TABLES=()
declare -a MAX_ROWS=()
while IFS=$'\t' read -r table max_rows; do
	[[ -n "$table" ]] || continue
	TABLES[${#TABLES[@]}]="$table"
	MAX_ROWS[${#MAX_ROWS[@]}]="$max_rows"
done < <(
	without_pat python3 - "$CONFIG" <<'PY'
import re
import sys
import tomllib

with open(sys.argv[1], "rb") as stream:
    root = tomllib.load(stream)
try:
    targets = root["modules"]["datainsight"]["snapshot_tables"]
except (KeyError, TypeError):
    raise SystemExit("missing modules.datainsight.snapshot_tables")
if not isinstance(targets, list) or not targets:
    raise SystemExit("snapshot_tables must contain at least one table")
for index, target in enumerate(targets):
    if not isinstance(target, dict):
        raise SystemExit(f"snapshot_tables[{index}] must be a table")
    table = target.get("table")
    if not isinstance(table, str) or not re.fullmatch(r"[a-z_][a-z0-9_]*", table):
        raise SystemExit(f"snapshot_tables[{index}] has an invalid table name")
    max_rows = target.get("max_rows", 0)
    if not isinstance(max_rows, int) or isinstance(max_rows, bool) or max_rows < 0:
        raise SystemExit(f"snapshot_tables[{index}] has an invalid max_rows")
    if max_rows == 0:
        max_rows = 10000
    print(f"{table}\t{max_rows}")
PY
)

[[ "${#TABLES[@]}" -gt 0 ]] || die "no snapshot tables configured"
[[ "${#TABLES[@]}" -eq "${#MAX_ROWS[@]}" ]] || die "invalid snapshot table configuration"

TARGET="$CATALOG.$SCHEMA"
printf 'Lakehouse snapshot live check\n'
printf '  Target: %s\n' "$TARGET"
printf '  Temporal: %s namespace=%s schedule=%s\n' "$ADDRESS" "$NAMESPACE" "$SCHEDULE_ID"
printf '  Configured tables affected by every trigger:\n'
for ((i = 0; i < ${#TABLES[@]}; i++)); do
	printf '    - %s (max_rows=%s)\n' "${TABLES[$i]}" "${MAX_ROWS[$i]}"
done
if $IDEMPOTENCY; then
	printf '  Idempotency mode: the complete schedule will be triggered twice.\n'
fi
printf '\n'

if [[ "$PAT_SOURCE_KIND" == literal ]]; then
	printf 'WARNING: databricks_pat appears literal in TOML; this helper ignores it and accepts only DATABRICKS_PAT.\n' >&2
fi

if [[ "$MODE" == dry-run ]]; then
	printf 'DRY RUN: no external service was contacted and no paid or mutating action was performed.\n'
	printf 'Use --execute --acknowledge %s after reading README.md.\n' "$TARGET"
	exit 0
fi

[[ "$ACKNOWLEDGEMENT" == "$TARGET" ]] || die "--acknowledge must exactly match $TARGET"
[[ -n "$SNAPSHOT_DATABRICKS_PAT" ]] || die "DATABRICKS_PAT is required with --execute"
require_command temporal
require_command psql
require_command curl

temporal_describe() {
	local command_timeout="${1:-$TIMEOUT}"
	without_pat temporal schedule describe \
		--schedule-id "$SCHEDULE_ID" \
		--address "$ADDRESS" \
		--namespace "$NAMESPACE" \
		--command-timeout "${command_timeout}s" \
		--output json \
		--color never
}

schedule_running_count() {
	without_pat python3 -c '
import json, sys
d = json.load(sys.stdin)
info = d.get("info")
if not isinstance(info, dict):
    raise SystemExit("schedule describe output lacks info")
running = info.get("runningWorkflows", [])
if not isinstance(running, list):
    raise SystemExit("schedule describe output lacks info.runningWorkflows")
print(len(running))
'
}

schedule_action_pairs() {
	without_pat python3 -c '
import json, sys
d = json.load(sys.stdin)
info = d.get("info")
if not isinstance(info, dict):
    raise SystemExit("schedule describe output lacks info")
recent_actions = info.get("recentActions", [])
if not isinstance(recent_actions, list):
    raise SystemExit("schedule describe output lacks info.recentActions")
for action in recent_actions:
    result = action.get("startWorkflowResult") if isinstance(action, dict) else None
    if not isinstance(result, dict):
        continue
    workflow_id = result.get("workflowId")
    run_id = result.get("runId")
    if not isinstance(workflow_id, str) or not isinstance(run_id, str):
        continue
    if any(c in workflow_id or c in run_id for c in "\t\r\n"):
        raise SystemExit("workflow identifiers contain control characters")
    print(f"{workflow_id}\t{run_id}")
'
}

INITIAL_SCHEDULE_JSON="$(temporal_describe)" || die "could not describe $SCHEDULE_ID"
RUNNING_COUNT="$(printf '%s' "$INITIAL_SCHEDULE_JSON" | schedule_running_count)" || die "could not read runningWorkflows"
[[ "$RUNNING_COUNT" == 0 ]] || die "$SCHEDULE_ID already has a running workflow; wait for it to finish"

safe_trigger_baseline() {
	local schedule_json running_count
	schedule_json="$(temporal_describe)" || die "could not refresh $SCHEDULE_ID before trigger"
	running_count="$(printf '%s' "$schedule_json" | schedule_running_count)" || die "could not read runningWorkflows before trigger"
	[[ "$running_count" == 0 ]] || die "$SCHEDULE_ID already has a running workflow; wait for it to finish"
	printf '%s' "$schedule_json" | schedule_action_pairs
}

if ! $ASSUME_YES; then
	[[ -t 0 ]] || die "interactive confirmation is required unless --yes is supplied"
	printf 'Type yes to allow paid SQL queries and trigger every displayed table: '
	IFS= read -r confirmation
	[[ "$confirmation" == yes ]] || die "confirmation declined"
fi

printf 'Confirmed target %s; beginning live checks.\n' "$TARGET"

if [[ "$MAX_POLLS" -eq 0 ]]; then
	if [[ "$POLL_SECONDS" -eq 0 ]]; then
		MAX_POLLS=$((TIMEOUT + 1))
	else
		MAX_POLLS=$((TIMEOUT / POLL_SECONDS + 1))
	fi
fi

remaining_seconds() {
	local deadline="$1"
	local remaining=$((deadline - SECONDS))
	[[ "$remaining" -gt 0 ]] || return 1
	printf '%s\n' "$remaining"
}

sleep_with_deadline() {
	local deadline="$1"
	local remaining delay
	remaining="$(remaining_seconds "$deadline")" || return 1
	delay="$POLL_SECONDS"
	if [[ "$delay" -gt "$remaining" ]]; then
		delay="$remaining"
	fi
	if [[ "$delay" -gt 0 ]]; then
		without_pat sleep "$delay"
	fi
}

curl_json() {
	local method="$1"
	local url="$2"
	local payload="${3:-}"
	local request_timeout="${4:-$TIMEOUT}"
	local response
	local status
	set +e
	if [[ -n "$payload" ]]; then
		response="$(
			curl \
				--silent --show-error --fail-with-body --max-time "$request_timeout" \
				--request "$method" \
				--header @<(printf 'Authorization: Bearer %s\n' "$SNAPSHOT_DATABRICKS_PAT") \
				--header 'Content-Type: application/json' \
				--data "$payload" \
				"$url" 2>&1
		)"
		status=$?
	else
		response="$(
			curl \
				--silent --show-error --fail-with-body --max-time "$request_timeout" \
				--request "$method" \
				--header @<(printf 'Authorization: Bearer %s\n' "$SNAPSHOT_DATABRICKS_PAT") \
				"$url" 2>&1
		)"
		status=$?
	fi
	set -e
	[[ "$status" -eq 0 ]] || die "Databricks SQL request failed (response suppressed)"
	printf '%s' "$response"
}

sql_fields() {
	without_pat python3 -c '
import json, sys
d = json.load(sys.stdin)
status = d.get("status")
if not isinstance(status, dict) or not isinstance(status.get("state"), str):
    raise SystemExit("statement response lacks status.state")
state = status["state"]
statement_id = d.get("statement_id", "")
if not isinstance(statement_id, str):
    raise SystemExit("statement_id is not a string")
error = status.get("error")
code = ""
message = ""
if isinstance(error, dict):
    if isinstance(error.get("error_code"), str):
        code = error["error_code"]
    if isinstance(error.get("message"), str):
        message = error["message"]
# A missing relation arrives as error_code BAD_REQUEST with the
# [TABLE_OR_VIEW_NOT_FOUND] tag only in the message text, while other
# responses carry the tag in error_code itself. Normalise both shapes to the
# field the caller tests so a not-yet-created destination reads as absent.
if "[TABLE_OR_VIEW_NOT_FOUND]" in message:
    code = "TABLE_OR_VIEW_NOT_FOUND"
value = ""
if state == "SUCCEEDED":
    rows = d.get("result", {}).get("data_array")
    if not isinstance(rows, list) or len(rows) != 1 or not isinstance(rows[0], list) or len(rows[0]) != 1:
        raise SystemExit("statement result is not a single count")
    value = str(rows[0][0])
for item in (state, statement_id, code, value):
    if "|" in item or "\n" in item or "\r" in item:
        raise SystemExit("statement response contains unsupported control characters")
print("|".join((state, statement_id, code, value)))
'
}

dbx_count() {
	local table="$1"
	local deadline=$((SECONDS + TIMEOUT))
	local statement="SELECT COUNT(*) FROM \`$CATALOG\`.\`$SCHEMA\`.\`$table\`"
	local payload
	payload="$(
		without_pat python3 - "$WAREHOUSE_ID" "$statement" <<'PY'
import json
import sys
print(json.dumps({"warehouse_id": sys.argv[1], "statement": sys.argv[2], "wait_timeout": "30s"}))
PY
	)"
	local response remaining
	remaining="$(remaining_seconds "$deadline")" || die "Databricks SQL did not finish before timeout"
	response="$(curl_json POST "$WORKSPACE_URL/api/2.0/sql/statements" "$payload" "$remaining")"
	local polls=0
	while true; do
		local fields state statement_id error_code value
		fields="$(printf '%s' "$response" | sql_fields)" || die "malformed Databricks SQL response"
		IFS='|' read -r state statement_id error_code value <<<"$fields"
		case "$state" in
		SUCCEEDED)
			[[ "$value" =~ ^[0-9]+$ ]] || die "Databricks SQL returned a non-integer count"
			printf '%s\n' "$value"
			return 0
			;;
		PENDING | RUNNING)
			[[ -n "$statement_id" ]] || die "Databricks SQL $state response lacks statement_id"
			polls=$((polls + 1))
			[[ "$polls" -le "$MAX_POLLS" ]] || die "Databricks SQL did not finish before timeout"
			sleep_with_deadline "$deadline" || die "Databricks SQL did not finish before timeout"
			remaining="$(remaining_seconds "$deadline")" || die "Databricks SQL did not finish before timeout"
			response="$(curl_json GET "$WORKSPACE_URL/api/2.0/sql/statements/$statement_id" "" "$remaining")"
			;;
		FAILED)
			if [[ "$error_code" == TABLE_OR_VIEW_NOT_FOUND ]]; then
				printf '%s\n' -1
				return 0
			fi
			die "Databricks SQL ended in FAILED (details suppressed)"
			;;
		CANCELED | CLOSED) die "Databricks SQL ended in $state" ;;
		*) die "Databricks SQL returned an unexpected state (details suppressed)" ;;
		esac
	done
}

pg_count() {
	local table="$1"
	local max_rows="$2"
	local result status pg_options
	pg_options="${PGOPTIONS:-} -c statement_timeout=${TIMEOUT}s"
	set +e
	result="$(
		env PGCONNECT_TIMEOUT="$TIMEOUT" PGOPTIONS="$pg_options" \
			psql --no-psqlrc --tuples-only --no-align --set ON_ERROR_STOP=1 \
			--command "SELECT LEAST(COUNT(*), $max_rows) FROM public.$table;" 2>&1
	)"
	status=$?
	set -e
	[[ "$status" -eq 0 ]] || die "PostgreSQL count query failed for $table (details suppressed)"
	result="${result//[[:space:]]/}"
	[[ "$result" =~ ^[0-9]+$ ]] || die "PostgreSQL returned a non-integer count for $table"
	printf '%s\n' "$result"
}

trigger_and_wait() {
	local baseline_actions="$1"
	local deadline=$((SECONDS + TIMEOUT))
	local remaining
	remaining="$(remaining_seconds "$deadline")" || die "schedule trigger timed out"
	without_pat temporal schedule trigger \
		--schedule-id "$SCHEDULE_ID" \
		--address "$ADDRESS" \
		--namespace "$NAMESPACE" \
		--command-timeout "${remaining}s" \
		--color never >/dev/null || die "could not trigger $SCHEDULE_ID"

	local poll schedule_json new_pairs new_count workflow_id run_id
	for ((poll = 1; poll <= MAX_POLLS; poll++)); do
		remaining="$(remaining_seconds "$deadline")" || die "schedule trigger did not expose exactly one new workflow execution before timeout"
		schedule_json="$(temporal_describe "$remaining")" || die "could not describe schedule after trigger"
		new_pairs="$(
			printf '%s' "$schedule_json" | without_pat python3 -c '
import json, sys
baseline = {line for line in sys.argv[1].splitlines() if line}
d = json.load(sys.stdin)
info = d.get("info")
if not isinstance(info, dict):
    raise SystemExit("schedule describe output lacks info")
recent_actions = info.get("recentActions", [])
if not isinstance(recent_actions, list):
    raise SystemExit("schedule describe output lacks info.recentActions")
current = set()
for action in recent_actions:
    result = action.get("startWorkflowResult") if isinstance(action, dict) else None
    if not isinstance(result, dict):
        continue
    workflow_id = result.get("workflowId")
    run_id = result.get("runId")
    if isinstance(workflow_id, str) and isinstance(run_id, str):
        current.add(f"{workflow_id}\t{run_id}")
for pair in sorted(current - baseline):
    print(pair)
' "$baseline_actions"
		)" || die "could not correlate the triggered workflow"
		new_count=0
		workflow_id=""
		run_id=""
		while IFS=$'\t' read -r candidate_workflow candidate_run; do
			[[ -n "$candidate_workflow" && -n "$candidate_run" ]] || continue
			new_count=$((new_count + 1))
			workflow_id="$candidate_workflow"
			run_id="$candidate_run"
		done <<<"$new_pairs"
		if [[ "$new_count" -gt 1 ]]; then
			die "schedule trigger did not expose exactly one new workflow execution"
		fi
		if [[ "$new_count" -eq 1 ]]; then
			remaining="$(remaining_seconds "$deadline")" || die "triggered workflow did not complete before timeout"
			without_pat temporal workflow result \
				--workflow-id "$workflow_id" \
				--run-id "$run_id" \
				--address "$ADDRESS" \
				--namespace "$NAMESPACE" \
				--command-timeout "${remaining}s" \
				--output none \
				--color never >/dev/null || die "triggered workflow did not complete successfully"
			printf '%s\t%s\n' "$workflow_id" "$run_id"
			return 0
		fi
		sleep_with_deadline "$deadline" || die "schedule trigger did not expose exactly one new workflow execution before timeout"
	done
	die "schedule trigger did not expose exactly one new workflow execution before timeout"
}

declare -a SOURCE_COUNTS=()
declare -a BEFORE_COUNTS=()
declare -a AFTER_COUNTS=()

printf 'Reading source and destination counts for every configured table...\n'
for ((i = 0; i < ${#TABLES[@]}; i++)); do
	SOURCE_COUNTS[$i]="$(pg_count "${TABLES[$i]}" "${MAX_ROWS[$i]}")"
	BEFORE_COUNTS[$i]="$(dbx_count "${TABLES[$i]}")"
done

printf 'Triggering the complete %s schedule...\n' "$SCHEDULE_ID"
BASELINE_ACTIONS="$(safe_trigger_baseline)" || die "could not prepare schedule trigger"
trigger_and_wait "$BASELINE_ACTIONS" >/dev/null

for ((i = 0; i < ${#TABLES[@]}; i++)); do
	AFTER_COUNTS[$i]="$(dbx_count "${TABLES[$i]}")"
	if [[ "${SOURCE_COUNTS[$i]}" -eq 0 ]]; then
		[[ "${AFTER_COUNTS[$i]}" == "${BEFORE_COUNTS[$i]}" ]] ||
			die "${TABLES[$i]} has an empty source, but destination count changed from ${BEFORE_COUNTS[$i]} to ${AFTER_COUNTS[$i]}"
	else
		[[ "${AFTER_COUNTS[$i]}" == "${SOURCE_COUNTS[$i]}" ]] ||
			die "${TABLES[$i]} count mismatch: source=${SOURCE_COUNTS[$i]} destination=${AFTER_COUNTS[$i]}"
	fi
	printf '%s: source=%s before=%s after=%s\n' \
		"${TABLES[$i]}" "${SOURCE_COUNTS[$i]}" "${BEFORE_COUNTS[$i]}" "${AFTER_COUNTS[$i]}"
done

if $IDEMPOTENCY; then
	SECOND_BASELINE="$(safe_trigger_baseline)" || die "could not prepare idempotency trigger"
	printf 'Triggering the complete schedule a second time for idempotency...\n'
	trigger_and_wait "$SECOND_BASELINE" >/dev/null
	for ((i = 0; i < ${#TABLES[@]}; i++)); do
		second_after="$(dbx_count "${TABLES[$i]}")"
		if [[ "${SOURCE_COUNTS[$i]}" -eq 0 ]]; then
			[[ "$second_after" == "${AFTER_COUNTS[$i]}" ]] ||
				die "${TABLES[$i]} empty-source destination changed during idempotency run"
		else
			[[ "$second_after" == "${SOURCE_COUNTS[$i]}" ]] ||
				die "${TABLES[$i]} count mismatch after idempotency run"
		fi
		printf '%s: second after=%s\n' "${TABLES[$i]}" "$second_after"
	done
fi

printf '\nPASS: every configured table satisfied its count invariant.\n'
printf 'Counts do not prove content equality, freshness, or that a refresh occurred.\n'
printf 'A successful workflow can still contain a suppressed per-table failure; inspect lakehouse sync logs when results are suspicious.\n'
