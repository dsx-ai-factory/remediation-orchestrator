#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Tests workspace_status.sh's STABLE_NRO_VERSION release tag selection and its clean
# STABLE_NRO_REVISION in throwaway git repositories, with real git and no user or system
# git configuration.

set -euo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/workspace_status.sh"
REAL_GIT="$(command -v git)"

export HOME="${TEST_TMPDIR}"
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com

assert_line() {
	local file="$1"
	local expected="$2"
	grep -Fx "${expected}" "${file}" >/dev/null || {
		echo "missing expected line: ${expected}" >&2
		cat "${file}" >&2
		exit 1
	}
}

assert_match() {
	local file="$1"
	local pattern="$2"
	grep -q "${pattern}" "${file}" || {
		echo "missing output matching: ${pattern}" >&2
		cat "${file}" >&2
		exit 1
	}
}

assert_absent() {
	local file="$1"
	local pattern="$2"
	if grep -q "${pattern}" "${file}"; then
		echo "unexpected output matching: ${pattern}" >&2
		cat "${file}" >&2
		exit 1
	fi
}

# new_repo NAME: creates a repository with one commit of a tracked file and enters it.
# Git ignores the status.txt that run_status writes.
new_repo() {
	local repo="${TEST_TMPDIR}/$1"
	mkdir -p "${repo}"
	cd "${repo}"
	git -c init.defaultBranch=main init -q
	echo status.txt >.git/info/exclude
	echo tracked >tracked.txt
	git add tracked.txt
	git commit -q -m initial
}

run_status() {
	bash "${SCRIPT}" >status.txt
}

test_release_tag_selection() {
	new_repo release
	run_status
	assert_match status.txt '^STABLE_DATE [0-9]'
	assert_absent status.txt '^STABLE_NRO_VERSION '

	git tag v0.1.0-rc.9
	git tag v0.1.0-rc.10
	git tag v0.1.0
	run_status
	assert_line status.txt "STABLE_NRO_VERSION 0.1.0"

	git tag -d v0.1.0 >/dev/null
	run_status
	assert_line status.txt "STABLE_NRO_VERSION 0.1.0-rc.10"

	echo ignored >ignored.local.yaml
	echo ignored.local.yaml >>.git/info/exclude
	run_status
	assert_line status.txt "STABLE_NRO_VERSION 0.1.0-rc.10"

	echo untracked >untracked.txt
	run_status
	assert_absent status.txt '^STABLE_NRO_VERSION '
	rm untracked.txt

	echo modified >tracked.txt
	run_status
	assert_absent status.txt '^STABLE_NRO_VERSION '
}

test_rejects_non_release_tags() {
	local tag
	for tag in v00.00.01 v0.1.0-rc.0; do
		new_repo "reject-${tag}"
		git tag "${tag}"
		run_status
		assert_absent status.txt '^STABLE_NRO_VERSION '
	done
}

test_git_status_failure() {
	new_repo status-failure
	git tag v0.1.0
	run_status
	assert_line status.txt "STABLE_NRO_VERSION 0.1.0"
	assert_line status.txt "STABLE_NRO_REVISION $(git rev-parse HEAD)"

	mkdir -p bin
	cat >bin/git <<SH
#!/usr/bin/env bash
if [[ "\${1:-}" == status ]]; then
	exit 128
fi
exec "${REAL_GIT}" "\$@"
SH
	chmod +x bin/git
	PATH="${PWD}/bin:${PATH}" bash "${SCRIPT}" >status.txt
	assert_absent status.txt '^STABLE_NRO_VERSION '
	assert_absent status.txt '^STABLE_NRO_REVISION '
}

# The revision needs a clean checkout but no tag; an untracked file makes it unclean.
test_clean_revision() {
	new_repo revision
	local head
	head="$(git rev-parse HEAD)"
	run_status
	assert_line status.txt "STABLE_NRO_REVISION ${head}"

	echo untracked >untracked.txt
	run_status
	assert_absent status.txt '^STABLE_NRO_REVISION '
	assert_line status.txt "STABLE_GIT_COMMIT ${head}"

	git config status.showUntrackedFiles no
	run_status
	assert_absent status.txt '^STABLE_NRO_REVISION '
	git config --unset status.showUntrackedFiles
	rm untracked.txt

	echo modified >tracked.txt
	run_status
	assert_absent status.txt '^STABLE_NRO_REVISION '
	assert_line status.txt "STABLE_GIT_COMMIT ${head}"
}

test_release_tag_selection
test_rejects_non_release_tags
test_git_status_failure
test_clean_revision
