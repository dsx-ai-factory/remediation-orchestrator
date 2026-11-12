#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Bazel workspace status for --config=stamp: the stable keys that rules/go/defs.bzl
# writes into the NRO binary. --config=stamp also gives the bundle's charts a clean
# checkout's commit as STABLE_NRO_REVISION and a release tag's version as
# STABLE_NRO_VERSION. A key whose command fails, as outside a git checkout, is left out.

# status KEY COMMAND...: prints KEY and the command's output when it succeeds.
status() {
	local value
	if value="$("${@:2}" 2>/dev/null)" && [[ -n "${value}" ]]; then
		echo "$1 ${value}"
	fi
}

# clean: succeeds when no file differs from HEAD and no untracked file exists, since
# Bazel globs read untracked files. Git-ignored files do not count. The explicit
# --untracked-files overrides a status.showUntrackedFiles=no setting.
clean() {
	local changes
	changes="$(git status --porcelain --untracked-files=normal)" && [[ -z "${changes}" ]]
}

# release_revision: the commit of a clean HEAD.
# CI-test: Dirty checkouts must not claim a reproducible release revision.
release_revision() {
	clean || return 1
	git rev-parse HEAD
}

# release_version: the vX.Y.Z or vX.Y.Z-rc.N release tag of a clean HEAD, without the v.
# A promoted release shares its commit with its candidates; the final tag sorts first.
release_version() {
	clean || return 1
	git -c versionsort.suffix=-rc tag --points-at HEAD --list 'v[0-9]*' --sort=-version:refname |
		sed -nE '/^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$/{s/^v//;p;q;}'
}

status STABLE_DATE date -u +%Y-%m-%dT%H:%M:%SZ
status STABLE_NRO_REVISION release_revision
status STABLE_NRO_VERSION release_version
status STABLE_GIT_COMMIT git rev-parse HEAD
status STABLE_GIT_TAG git describe --match="v[0-9]*" --always --tags --dirty=".dirty"
status STABLE_GIT_COMMIT_TIMESTAMP git show -s --format=%cI HEAD
