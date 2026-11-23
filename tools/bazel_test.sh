#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Tests the tools/bazel wrapper with a fake Bazel that records its arguments.

set -euo pipefail

WRAPPER="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/bazel"
ARGS="${TEST_TMPDIR}/args.txt"

export BAZEL_REAL="${TEST_TMPDIR}/fake-bazel"
cat >"${BAZEL_REAL}" <<EOF
#!/usr/bin/env bash
: >"${ARGS}"
for arg in "\$@"; do
	printf '%s\n' "\${arg}" >>"${ARGS}"
done
EOF
chmod +x "${BAZEL_REAL}"

# expect_args LINE...: the fake Bazel got exactly these arguments, one per line.
expect_args() {
	local expected
	expected="$(printf '%s\n' "$@")"
	if [[ "$(cat "${ARGS}")" != "${expected}" ]]; then
		echo "expected arguments:" >&2
		echo "${expected}" >&2
		echo "got:" >&2
		cat "${ARGS}" >&2
		exit 1
	fi
}

test_passes_arguments_unchanged_without_events_dir() {
	unset NRO_BAZEL_EVENTS_DIR
	"${WRAPPER}" test --config=ci -- //... -//docs:docusaurus_test
	expect_args test --config=ci -- //... -//docs:docusaurus_test
}

test_adds_event_file_after_command() {
	export NRO_BAZEL_EVENTS_DIR="${TEST_TMPDIR}/events"
	"${WRAPPER}" test --config=ci -- //...
	local flag
	flag="$(sed -n 2p "${ARGS}")"
	if [[ "${flag}" != "--build_event_binary_file=${NRO_BAZEL_EVENTS_DIR}/"*.bin ]]; then
		echo "unexpected event file flag: ${flag}" >&2
		exit 1
	fi
	expect_args test "${flag}" --config=ci -- //...
	if [[ ! -d "${NRO_BAZEL_EVENTS_DIR}" ]]; then
		echo "events directory was not created" >&2
		exit 1
	fi
}

test_gives_each_command_its_own_event_file() {
	export NRO_BAZEL_EVENTS_DIR="${TEST_TMPDIR}/events"
	"${WRAPPER}" build //...
	local first
	first="$(sed -n 2p "${ARGS}")"
	"${WRAPPER}" build //...
	if [[ "$(sed -n 2p "${ARGS}")" == "${first}" ]]; then
		echo "two commands got the same event file: ${first}" >&2
		exit 1
	fi
}

test_passes_no_arguments_unchanged() {
	export NRO_BAZEL_EVENTS_DIR="${TEST_TMPDIR}/events"
	"${WRAPPER}"
	if [[ -s "${ARGS}" ]]; then
		echo "expected no arguments, got:" >&2
		cat "${ARGS}" >&2
		exit 1
	fi
}

test_passes_arguments_unchanged_without_events_dir
test_adds_event_file_after_command
test_gives_each_command_its_own_event_file
test_passes_no_arguments_unchanged
