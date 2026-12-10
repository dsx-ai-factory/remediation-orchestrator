#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Runs the delta() helper from cdc_test_lib.sh against a fake curl and checks
# that the Databricks token reaches the request headers but not the curl argv.

set -euo pipefail

if [[ $# -gt 0 ]]; then
	LIB="$1"
	[[ "$LIB" == /* ]] || LIB="$PWD/$LIB"
else
	LIB="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/cdc_test_lib.sh"
fi
TEST_ROOT="$(mktemp -d "${TEST_TMPDIR:-${TMPDIR:-/tmp}}/cdc-test-lib-test.XXXXXX")"
trap 'rm -rf "$TEST_ROOT"' EXIT

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

TOKEN="example-databricks-token"
export FAKE_CURL_STATE="$TEST_ROOT/state"
mkdir -p "$TEST_ROOT/bin" "$FAKE_CURL_STATE"

cat >"$TEST_ROOT/bin/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$@" >"$FAKE_CURL_STATE/argv"
: >"$FAKE_CURL_STATE/headers"
while [[ $# -gt 0 ]]; do
	case "$1" in
	-H | --header)
		if [[ "$2" == @* ]]; then
			cat "${2#@}" >>"$FAKE_CURL_STATE/headers"
		else
			printf '%s\n' "$2" >>"$FAKE_CURL_STATE/headers"
		fi
		shift 2
		;;
	*)
		shift
		;;
	esac
done
printf '%s\n' '{"result":{"data_array":[["42"]]}}'
EOF
chmod +x "$TEST_ROOT/bin/curl"

test_delta_keeps_token_off_curl_argv() {
	local output
	output="$(
		export PATH="$TEST_ROOT/bin:$PATH"
		export DATABRICKS_TOKEN="$TOKEN"
		export DATABRICKS_WORKSPACE_URL="https://databricks.example.com"
		export DATABRICKS_HTTP_PATH="/sql/1.0/warehouses/example-warehouse"
		export CATALOG="example_catalog"
		# shellcheck disable=SC1090
		source "$LIB"
		delta "SELECT 1"
	)"

	[[ "$output" == "42" ]] || fail "delta returned '$output', want 42"
	if grep -qF "$TOKEN" "$FAKE_CURL_STATE/argv"; then
		fail "Databricks token is on the curl argv"
	fi
	grep -qxF "Authorization: Bearer $TOKEN" "$FAKE_CURL_STATE/headers" ||
		fail "Authorization header did not reach curl"
}

test_delta_keeps_token_off_curl_argv
