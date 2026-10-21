#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Projected from NVIDIA's primary repository. Changes made here are temporary
# and will be replaced by the next projection.
#
# Reports whether a run changes any of the given paths, so a workflow can skip
# a job with `if:` instead of filtering the whole workflow. A skipped job still
# reports a result that satisfies a required check. A workflow left out by an
# `on.push.paths` filter reports nothing, which leaves the check pending, and
# that filter compares a push with the previous push rather than with the pull
# request's merge base.
#
# Usage: detect_changes.sh <name> <pathspec>...
#
# Writes <name>=true or <name>=false to $GITHUB_OUTPUT. Pathspecs are git glob
# pathspecs, so `**/package.json` also matches the root package.json. The diff
# is taken from:
#
#   push to any branch but the default: the merge base with the default branch
#   merge_group: the merge queue entry's base commit
#
# Pushes to the default branch and every other event run the full suite. A
# comparison that cannot be made also reports true, so a job never skips on a
# diff that was not computed.
set -euo pipefail

if (($# < 2)); then
	echo "usage: $0 <name> <pathspec>..." >&2
	exit 2
fi
name="$1"
shift

report() {
	echo "${name}=$1" >>"${GITHUB_OUTPUT}"
	echo "${name}=$1: $2"
}

default_branch="${DEFAULT_BRANCH:-}"
case "${GITHUB_EVENT_NAME}" in
merge_group)
	base="${MERGE_GROUP_BASE_SHA:-}"
	if [[ -z "${base}" ]]; then
		report true "the merge group event has no base commit"
		exit 0
	fi
	;;
push)
	if [[ -n "${default_branch}" && "${GITHUB_REF_NAME}" == "${default_branch}" ]]; then
		report true "pushes to ${default_branch} run the full suite"
		exit 0
	fi
	if ! base="$(git merge-base HEAD "refs/remotes/origin/${default_branch}" 2>/dev/null)"; then
		report true "no merge base with the default branch '${default_branch}'"
		exit 0
	fi
	;;
*)
	report true "${GITHUB_EVENT_NAME} runs the full suite"
	exit 0
	;;
esac

# Renames are listed as a deletion and an addition so both paths are matched,
# and the comparison never needs file contents from a blobless clone.
if ! changed="$(GIT_GLOB_PATHSPECS=1 git diff --name-only --no-renames "${base}" HEAD -- "$@")"; then
	report true "could not diff HEAD against ${base}"
	exit 0
fi
if [[ -z "${changed}" ]]; then
	report false "no matching path changed since ${base}"
	exit 0
fi
echo "Matching paths changed since ${base}:"
sed 's/^/  /' <<<"${changed}"
report true "matching paths changed since ${base}"
