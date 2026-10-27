#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Test-facing use: run this script through the Bazel sh_test target to exercise
# snapshot_smoke_test.sh with a temporary configuration and fake external
# commands. It verifies safety gates, command flow, failure handling, and secret
# isolation without requiring live Temporal, PostgreSQL, or Databricks access.
#
# Unlike snapshot_smoke_test.sh, this file is not an operator smoke test and
# cannot prove that a deployed snapshot schedule or its external services work.

set -euo pipefail

if [[ $# -gt 0 ]]; then
	# Bazel supplies a data location relative to its runfiles working directory.
	SCRIPT="$1"
	[[ "$SCRIPT" == /* ]] || SCRIPT="$PWD/$SCRIPT"
else
	SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/snapshot_smoke_test.sh"
fi
if [[ -n "${TEST_TMPDIR:-}" ]]; then
	TEST_ROOT="${TEST_TMPDIR}/snapshot-smoke-test"
else
	TEST_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/snapshot-smoke-test.XXXXXX")"
	trap 'rm -rf "$TEST_ROOT"' EXIT
fi

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

[[ -x "$SCRIPT" ]] || fail "missing executable script: $SCRIPT"

FAKE_BIN="$TEST_ROOT/bin"
STATE_DIR="$TEST_ROOT/state"
CONFIG="$TEST_ROOT/config with spaces.toml"
PYTHON_LIB="$TEST_ROOT/python-lib"
SYSTEM_PYTHON="$(command -v python3)"
mkdir -p "$FAKE_BIN" "$STATE_DIR" "$PYTHON_LIB"

cat >"$CONFIG" <<'EOF'
[modules.datainsight]
databricks_workspace_url = "https://example.invalid"
databricks_http_path = "/sql/1.0/warehouses/example-warehouse"
databricks_catalog = "example_catalog"
databricks_schema = "example_schema"
databricks_pat = "{env:DATABRICKS_PAT}"

[[modules.datainsight.snapshot_tables]]
table = "example_alpha"
max_rows = 2

[[modules.datainsight.snapshot_tables]]
table = "example_beta"
max_rows = 0
EOF

# Bazel's shell-test environment can expose an older system Python even though
# the live-check prerequisite is Python 3.11. Supply only the stdlib tomllib
# interface needed by this public-neutral fixture; all other parsing remains in
# the real script under test.
cat >"$PYTHON_LIB/tomllib.py" <<'PY'
import ast


def load(stream):
    root = {}
    current = root
    for raw in stream.read().decode("utf-8").splitlines():
        line = raw.split("#", 1)[0].strip()
        if not line:
            continue
        if line.startswith("[[") and line.endswith("]]" ):
            path = line[2:-2].strip().split(".")
            parent = root
            for part in path[:-1]:
                parent = parent.setdefault(part, {})
            current = {}
            parent.setdefault(path[-1], []).append(current)
            continue
        if line.startswith("[") and line.endswith("]"):
            current = root
            for part in line[1:-1].strip().split("."):
                current = current.setdefault(part, {})
            continue
        key, value = (part.strip() for part in line.split("=", 1))
        current[key] = ast.literal_eval(value)
    return root
PY

cat >"$FAKE_BIN/python3" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ -z "${DATABRICKS_PAT+x}" ]] || {
	printf 'python3 inherited DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 90
}
[[ -z "${SNAPSHOT_DATABRICKS_PAT+x}" ]] || {
	printf 'python3 inherited SNAPSHOT_DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 90
}
exec env PYTHONPATH="$PYTHON_LIB${PYTHONPATH:+:$PYTHONPATH}" "$SYSTEM_PYTHON" "$@"
EOF

cat >"$FAKE_BIN/temporal" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ -z "${DATABRICKS_PAT+x}" ]] || {
	printf 'temporal inherited DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 91
}
[[ -z "${SNAPSHOT_DATABRICKS_PAT+x}" ]] || {
	printf 'temporal inherited SNAPSHOT_DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 91
}
printf 'temporal %s\n' "$*" >>"$CALL_LOG"

if [[ "$*" == *"schedule trigger"* ]]; then
	count=0
	[[ ! -f "$STATE_DIR/triggers" ]] || count="$(cat "$STATE_DIR/triggers")"
	printf '%s\n' "$((count + 1))" >"$STATE_DIR/triggers"
	exit 0
fi

if [[ "$*" == *"workflow result"* ]]; then
	triggers=0
	[[ ! -f "$STATE_DIR/triggers" ]] || triggers="$(cat "$STATE_DIR/triggers")"
	: >"$STATE_DIR/completed-$triggers"
	printf '{}\n'
	exit 0
fi

if [[ "$*" != *"schedule describe"* ]]; then
	printf 'unexpected temporal invocation\n' >&2
	exit 92
fi

if [[ "${SCENARIO:-success}" == temporal_failure ]]; then
	printf 'synthetic temporal failure\n' >&2
	exit 17
fi

triggers=0
[[ ! -f "$STATE_DIR/triggers" ]] || triggers="$(cat "$STATE_DIR/triggers")"
case "${SCENARIO:-success}" in
running)
	printf '%s\n' '{"info":{"runningWorkflows":[{"workflowId":"active-workflow","runId":"active-run"}],"recentActions":[]}}'
	;;
idle_omitted)
	if [[ "$triggers" -eq 0 ]]; then
		printf '%s\n' '{"info":{}}'
	else
		printf '%s\n' '{"info":{"recentActions":[{"startWorkflowResult":{"workflowId":"new-workflow-1","runId":"new-run-1"}}]}}'
	fi
	;;
correlation_none)
	printf '%s\n' '{"info":{"runningWorkflows":[],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}}]}}'
	;;
correlation_multiple)
	if [[ "$triggers" -eq 0 ]]; then
		printf '%s\n' '{"info":{"runningWorkflows":[],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}}]}}'
	else
		printf '%s\n' '{"info":{"runningWorkflows":[],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}},{"startWorkflowResult":{"workflowId":"new-workflow-a","runId":"new-run-a"}},{"startWorkflowResult":{"workflowId":"new-workflow-b","runId":"new-run-b"}}]}}'
	fi
	;;
idempotency_running)
	if [[ "$triggers" -eq 0 ]]; then
		printf '%s\n' '{"info":{"runningWorkflows":[],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}}]}}'
	else
		printf '%s\n' '{"info":{"runningWorkflows":[{"workflowId":"other-workflow","runId":"other-run"}],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}},{"startWorkflowResult":{"workflowId":"new-workflow-1","runId":"new-run-1"}}]}}'
	fi
	;;
*)
	if [[ "$triggers" -eq 0 ]]; then
		printf '%s\n' '{"info":{"runningWorkflows":[],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}}]}}'
	elif [[ "$triggers" -eq 1 ]]; then
		if [[ -f "$STATE_DIR/completed-1" ]]; then
			printf '%s\n' '{"info":{"runningWorkflows":[],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}},{"startWorkflowResult":{"workflowId":"new-workflow-1","runId":"new-run-1"}}]}}'
		else
			printf '%s\n' '{"info":{"runningWorkflows":[{"workflowId":"new-workflow-1","runId":"new-run-1"}],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}},{"startWorkflowResult":{"workflowId":"new-workflow-1","runId":"new-run-1"}}]}}'
		fi
	else
		printf '%s\n' '{"info":{"runningWorkflows":[{"workflowId":"new-workflow-2","runId":"new-run-2"}],"recentActions":[{"startWorkflowResult":{"workflowId":"old-workflow","runId":"old-run"}},{"startWorkflowResult":{"workflowId":"new-workflow-1","runId":"new-run-1"}},{"startWorkflowResult":{"workflowId":"new-workflow-2","runId":"new-run-2"}}]}}'
	fi
	;;
esac
EOF

cat >"$FAKE_BIN/psql" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ -z "${DATABRICKS_PAT+x}" ]] || {
	printf 'psql inherited DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 93
}
[[ -z "${SNAPSHOT_DATABRICKS_PAT+x}" ]] || {
	printf 'psql inherited SNAPSHOT_DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 93
}
[[ "$*" != *"$EXPECTED_PAT"* ]] || {
	printf 'curl received the PAT in argv\n' >>"$CALL_LOG"
	exit 99
}
printf 'psql %s\n' "$*" >>"$CALL_LOG"
printf 'psql-timeouts connect=%s options=%s\n' "${PGCONNECT_TIMEOUT:-}" "${PGOPTIONS:-}" >>"$CALL_LOG"
if [[ "${SCENARIO:-success}" == pg_failure ]]; then
	exit 19
fi
case "$*" in
*example_alpha*) printf '2\n' ;;
*example_beta*) printf '0\n' ;;
*) exit 94 ;;
esac
EOF

cat >"$FAKE_BIN/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ -z "${DATABRICKS_PAT+x}" ]] || {
	printf 'curl inherited DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 95
}
[[ -z "${SNAPSHOT_DATABRICKS_PAT+x}" ]] || {
	printf 'curl inherited SNAPSHOT_DATABRICKS_PAT\n' >>"$CALL_LOG"
	exit 95
}

payload=''
header_file=''
url=''
max_time=''
while [[ $# -gt 0 ]]; do
	case "$1" in
	--data | -d)
		payload="${2:-}"
		shift 2
		;;
	--header | -H)
		if [[ "${2:-}" == @* ]]; then
			header_file="${2#@}"
		fi
		shift 2
		;;
	--max-time)
		max_time="${2:-}"
		shift 2
		;;
	http://* | https://*)
		url="$1"
		shift
		;;
	*) shift ;;
	esac
done

[[ -n "$header_file" ]] || exit 96
[[ -n "$max_time" ]] || exit 96
IFS= read -r header <"$header_file"
[[ "$header" == "Authorization: Bearer $EXPECTED_PAT" ]] || exit 97
printf 'curl max-time=%s %s\n' "$max_time" "$url" >>"$CALL_LOG"

if [[ "${SCENARIO:-success}" == curl_failure ]]; then
	exit 18
fi

if [[ -n "$payload" ]]; then
	case "$payload" in
	*example_alpha*) table=example_alpha ;;
	*example_beta*) table=example_beta ;;
	*) exit 98 ;;
	esac
	count=0
	count_file="$STATE_DIR/sql-$table"
	[[ ! -f "$count_file" ]] || count="$(cat "$count_file")"
	count=$((count + 1))
	printf '%s\n' "$count" >"$count_file"
	statement_id="$table-$count"
	case "${SCENARIO:-success}" in
	sql_failed)
		printf '{"statement_id":"%s","status":{"state":"FAILED","error":{"error_code":"BAD_REQUEST"}}}\n' "$statement_id"
		;;
	sql_canceled)
		printf '{"statement_id":"%s","status":{"state":"CANCELED"}}\n' "$statement_id"
		;;
	sql_closed)
		printf '{"statement_id":"%s","status":{"state":"CLOSED"}}\n' "$statement_id"
		;;
	sql_unexpected)
		printf '{"statement_id":"%s","status":{"state":"UNKNOWN"}}\n' "$statement_id"
		;;
	sql_reflected)
		printf '{"statement_id":"%s","status":{"state":"%s"}}\n' "$statement_id" "$EXPECTED_PAT"
		;;
	sql_malformed)
		printf '%s\n' '{}'
		;;
	sql_timeout)
		printf '{"statement_id":"%s","status":{"state":"PENDING"}}\n' "$statement_id"
		;;
	sql_poll)
		printf '{"statement_id":"%s","status":{"state":"PENDING"}}\n' "$statement_id"
		;;
	*)
		if [[ "${SCENARIO:-success}" == not_found_message && "$table" == example_alpha && "$count" -eq 1 ]]; then
			printf '{"statement_id":"%s","status":{"state":"FAILED","error":{"error_code":"BAD_REQUEST","message":"[TABLE_OR_VIEW_NOT_FOUND] The table or view example_alpha cannot be found."}}}\n' "$statement_id"
			exit 0
		fi
		if [[ "${SCENARIO:-success}" == not_found_code && "$table" == example_alpha && "$count" -eq 1 ]]; then
			printf '{"statement_id":"%s","status":{"state":"FAILED","error":{"error_code":"TABLE_OR_VIEW_NOT_FOUND"}}}\n' "$statement_id"
			exit 0
		fi
		value=5
		if [[ "$table" == example_alpha ]]; then
			if [[ "$count" -eq 1 ]]; then value=1; else value=2; fi
			if [[ "${SCENARIO:-success}" == mismatch && "$count" -gt 1 ]]; then value=9; fi
		fi
		if [[ "${SCENARIO:-success}" == empty_changed && "$table" == example_beta && "$count" -gt 1 ]]; then
			value=6
		fi
		printf '{"statement_id":"%s","status":{"state":"SUCCEEDED"},"result":{"data_array":[["%s"]]}}\n' "$statement_id" "$value"
		;;
	esac
	exit 0
fi

statement_id="${url##*/}"
if [[ "${SCENARIO:-success}" == sql_timeout ]]; then
	printf '{"statement_id":"%s","status":{"state":"PENDING"}}\n' "$statement_id"
	exit 0
fi
poll_file="$STATE_DIR/poll-$statement_id"
polls=0
[[ ! -f "$poll_file" ]] || polls="$(cat "$poll_file")"
polls=$((polls + 1))
printf '%s\n' "$polls" >"$poll_file"
if [[ "$polls" -eq 1 ]]; then
	printf '{"statement_id":"%s","status":{"state":"RUNNING"}}\n' "$statement_id"
	exit 0
fi
table="${statement_id%-*}"
ordinal="${statement_id##*-}"
value=5
if [[ "$table" == example_alpha ]]; then
	if [[ "$ordinal" -eq 1 ]]; then value=1; else value=2; fi
fi
if [[ "${SCENARIO:-success}" == empty_changed && "$table" == example_beta && "$ordinal" -gt 1 ]]; then
	value=6
fi
printf '{"statement_id":"%s","status":{"state":"SUCCEEDED"},"result":{"data_array":[["%s"]]}}\n' "$statement_id" "$value"
EOF

cat >"$FAKE_BIN/sleep" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF

chmod +x "$FAKE_BIN/python3" "$FAKE_BIN/temporal" "$FAKE_BIN/psql" "$FAKE_BIN/curl" "$FAKE_BIN/sleep"

assert_contains() {
	local file="$1"
	local expected="$2"
	grep -F -- "$expected" "$file" >/dev/null || fail "$file does not contain: $expected"
}

assert_not_contains() {
	local file="$1"
	local unexpected="$2"
	if grep -F -- "$unexpected" "$file" >/dev/null; then
		fail "$file unexpectedly contains: $unexpected"
	fi
}

run_case() {
	local name="$1"
	local expected_status="$2"
	shift 2
	local case_dir="$TEST_ROOT/$name"
	mkdir -p "$case_dir"
	rm -f "$STATE_DIR"/*
	: >"$case_dir/calls.log"
	local -a config_args=()
	if [[ "${OMIT_CONFIG:-false}" != true ]]; then
		config_args=(--config "$CONFIG")
	fi
	set +e
	env \
		PATH="$FAKE_BIN:$PATH" \
		CALL_LOG="$case_dir/calls.log" \
		STATE_DIR="$STATE_DIR" \
		PYTHON_LIB="$PYTHON_LIB" \
		SYSTEM_PYTHON="$SYSTEM_PYTHON" \
		SCENARIO="${SCENARIO:-success}" \
		EXPECTED_PAT="public-test-sentinel" \
		DATABRICKS_PAT="public-test-sentinel" \
		SNAPSHOT_DATABRICKS_PAT="preexisting-export-must-be-removed" \
		SNAPSHOT_SMOKE_POLL_SECONDS=0 \
		SNAPSHOT_SMOKE_MAX_POLLS=3 \
		"$SCRIPT" ${config_args[@]+"${config_args[@]}"} --namespace test-namespace --address 127.0.0.1:7233 --timeout 5 "$@" \
		>"$case_dir/stdout" 2>"$case_dir/stderr"
	local status=$?
	set -e
	if [[ "$status" -ne "$expected_status" ]]; then
		printf '%s\n' '--- stdout ---' >&2
		cat "$case_dir/stdout" >&2
		printf '%s\n' '--- stderr ---' >&2
		cat "$case_dir/stderr" >&2
		fail "$name exited $status, want $expected_status"
	fi
	if grep -R -F -- "public-test-sentinel" "$case_dir" >/dev/null; then
		fail "$name wrote or printed the PAT sentinel"
	fi
}

# Public tooling must never silently select a deployment configuration.
OMIT_CONFIG=true run_case config_required 2
assert_contains "$TEST_ROOT/config_required/stderr" "--config is required"
[[ ! -s "$TEST_ROOT/config_required/calls.log" ]] || fail "missing config reached an external service"

OMIT_CONFIG=true run_case help_without_config 0 --help
assert_contains "$TEST_ROOT/help_without_config/stdout" "Usage:"
[[ ! -s "$TEST_ROOT/help_without_config/calls.log" ]] || fail "help reached an external service"

run_case missing_config 2 --config "$TEST_ROOT/absent config.toml"
assert_contains "$TEST_ROOT/missing_config/stderr" "config file not found: $TEST_ROOT/absent config.toml"
[[ ! -s "$TEST_ROOT/missing_config/calls.log" ]] || fail "missing file reached an external service"

SCENARIO=success run_case dry_run 0
assert_contains "$TEST_ROOT/dry_run/stdout" "Target: example_catalog.example_schema"
assert_contains "$TEST_ROOT/dry_run/stdout" "example_alpha (max_rows=2)"
assert_contains "$TEST_ROOT/dry_run/stdout" "example_beta (max_rows=10000)"
assert_contains "$TEST_ROOT/dry_run/stdout" "DRY RUN"
[[ ! -s "$TEST_ROOT/dry_run/calls.log" ]] || fail "dry-run called an external service"

SCENARIO=success run_case wrong_ack 2 --execute --acknowledge wrong.target --yes
assert_contains "$TEST_ROOT/wrong_ack/stderr" "must exactly match example_catalog.example_schema"
[[ ! -s "$TEST_ROOT/wrong_ack/calls.log" ]] || fail "wrong acknowledgement reached an external service"

SCENARIO=running run_case running 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/running/stderr" "already has a running workflow"
assert_not_contains "$TEST_ROOT/running/calls.log" "schedule trigger"
assert_not_contains "$TEST_ROOT/running/calls.log" "curl "
assert_not_contains "$TEST_ROOT/running/calls.log" "psql "

SCENARIO=success run_case non_tty 2 --execute --acknowledge example_catalog.example_schema
assert_contains "$TEST_ROOT/non_tty/stderr" "interactive confirmation is required"
assert_not_contains "$TEST_ROOT/non_tty/calls.log" "schedule trigger"
assert_not_contains "$TEST_ROOT/non_tty/calls.log" "curl "
assert_not_contains "$TEST_ROOT/non_tty/calls.log" "psql "

SCENARIO=success run_case success 0 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/success/stdout" "example_alpha: source=2 before=1 after=2"
assert_contains "$TEST_ROOT/success/stdout" "example_beta: source=0 before=5 after=5"
assert_contains "$TEST_ROOT/success/stdout" "Counts do not prove content equality, freshness, or that a refresh occurred."
assert_contains "$TEST_ROOT/success/calls.log" "schedule trigger"
assert_contains "$TEST_ROOT/success/calls.log" "workflow result --workflow-id new-workflow-1 --run-id new-run-1"
assert_contains "$TEST_ROOT/success/calls.log" "--command-timeout 5s"
assert_contains "$TEST_ROOT/success/calls.log" "LEAST(COUNT(*), 2) FROM public.example_alpha"
assert_contains "$TEST_ROOT/success/calls.log" "LEAST(COUNT(*), 10000) FROM public.example_beta"
assert_contains "$TEST_ROOT/success/calls.log" "psql-timeouts connect=5"
assert_contains "$TEST_ROOT/success/calls.log" "statement_timeout=5s"
assert_contains "$TEST_ROOT/success/calls.log" "curl max-time=5"
first_trigger_line="$(grep -n -m1 'schedule trigger' "$TEST_ROOT/success/calls.log" | cut -d: -f1)"
describes_before_trigger="$(sed -n "1,${first_trigger_line}p" "$TEST_ROOT/success/calls.log" | grep -c 'schedule describe')"
[[ "$describes_before_trigger" -ge 2 ]] || fail "the schedule was not refreshed immediately before triggering"

SCENARIO=idle_omitted run_case idle_omitted 0 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/idle_omitted/calls.log" "workflow result --workflow-id new-workflow-1 --run-id new-run-1"

SCENARIO=success run_case idempotency 0 --execute --acknowledge example_catalog.example_schema --yes --idempotency
[[ "$(cat "$STATE_DIR/triggers")" -eq 2 ]] || fail "idempotency did not trigger the whole schedule twice"
assert_contains "$TEST_ROOT/idempotency/calls.log" "workflow result --workflow-id new-workflow-2 --run-id new-run-2"

SCENARIO=idempotency_running run_case idempotency_running 2 --execute --acknowledge example_catalog.example_schema --yes --idempotency
assert_contains "$TEST_ROOT/idempotency_running/stderr" "already has a running workflow"
[[ "$(cat "$STATE_DIR/triggers")" -eq 1 ]] || fail "idempotency triggered while another workflow was running"

SCENARIO=sql_poll run_case sql_poll 0 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_poll/calls.log" "/api/2.0/sql/statements/example_alpha-1"

SCENARIO=sql_failed run_case sql_failed 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_failed/stderr" "Databricks SQL ended in FAILED"
assert_not_contains "$TEST_ROOT/sql_failed/calls.log" "schedule trigger"

SCENARIO=not_found_message run_case not_found_message 0 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/not_found_message/stdout" "example_alpha: source=2 before=-1 after=2"
assert_not_contains "$TEST_ROOT/not_found_message/stderr" "Databricks SQL ended in FAILED"

SCENARIO=not_found_code run_case not_found_code 0 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/not_found_code/stdout" "example_alpha: source=2 before=-1 after=2"

SCENARIO=sql_canceled run_case sql_canceled 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_canceled/stderr" "Databricks SQL ended in CANCELED"

SCENARIO=sql_closed run_case sql_closed 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_closed/stderr" "Databricks SQL ended in CLOSED"

SCENARIO=sql_unexpected run_case sql_unexpected 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_unexpected/stderr" "Databricks SQL returned an unexpected state"

SCENARIO=sql_reflected run_case sql_reflected 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_reflected/stderr" "Databricks SQL returned an unexpected state"

SCENARIO=sql_malformed run_case sql_malformed 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_malformed/stderr" "malformed Databricks SQL response"

SCENARIO=sql_timeout run_case sql_timeout 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/sql_timeout/stderr" "Databricks SQL did not finish before timeout"

SCENARIO=pg_failure run_case pg_failure 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/pg_failure/stderr" "PostgreSQL count query failed for example_alpha"
assert_not_contains "$TEST_ROOT/pg_failure/calls.log" "curl "

SCENARIO=empty_changed run_case empty_changed 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/empty_changed/stderr" "has an empty source, but destination count changed"

SCENARIO=curl_failure run_case curl_failure 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/curl_failure/stderr" "Databricks SQL request failed (response suppressed)"
assert_not_contains "$TEST_ROOT/curl_failure/calls.log" "schedule trigger"

SCENARIO=temporal_failure run_case temporal_failure 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/temporal_failure/stderr" "could not describe schedule_lakehouse_sync"
assert_not_contains "$TEST_ROOT/temporal_failure/calls.log" "curl "
assert_not_contains "$TEST_ROOT/temporal_failure/calls.log" "psql "

SCENARIO=mismatch run_case mismatch 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/mismatch/stderr" "example_alpha count mismatch"

SCENARIO=correlation_none run_case correlation_none 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/correlation_none/stderr" "did not expose exactly one new workflow execution"

SCENARIO=correlation_multiple run_case correlation_multiple 2 --execute --acknowledge example_catalog.example_schema --yes
assert_contains "$TEST_ROOT/correlation_multiple/stderr" "did not expose exactly one new workflow execution"

if grep -R -F -- "public-test-sentinel" "$TEST_ROOT" >/dev/null; then
	fail "the PAT sentinel was written anywhere under the test root"
fi

printf 'PASS\n'
