#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Manual check of files/temporal-prerequisites.sh inside the admin-tools image.
# The offline suite uses a fake Temporal CLI; this runs the real shell and CLI
# against a throwaway `temporal server start-dev`, so run it after changing the
# script or the admin-tools image:
#
#   sh charts/remediation-orchestrator-bootstrap/tests/image_smoke.sh
#   IMAGE=registry.example.com/temporalio/admin-tools@sha256:... sh charts/remediation-orchestrator-bootstrap/tests/image_smoke.sh
#
# The default image is images.temporalAdminTools in helmfile/locks/upstream.lock.json;
# IMAGE overrides it with any full reference, such as a mirror or a digest.
# Needs Docker, python3 (unless IMAGE is set) and the image (pulled on first use).
# The container runs as a non-root user on a read-only root filesystem with the
# chart's files directory mounted read-only, like the Job. Exits non-zero when
# any check fails.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
files=$(cd "$here/../files" && pwd)
image=${IMAGE:-$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["images"]["temporalAdminTools"])' \
	"$here/../../../helmfile/locks/upstream.lock.json")}
echo "Image: $image"
docker run --rm -v "$files:/chart-files:ro" --user 10001:10001 -e HOME=/tmp -e USER=smoke --read-only --tmpfs /tmp \
	--entrypoint sh "$image" -c '
set -eu
export TEMPORAL_ADDRESS=127.0.0.1:7233 TEMPORAL_TLS=false NAMESPACE_RETENTION=72h \
  INTERVAL_SECONDS=1 TIMEOUT_SECONDS=60 COMMAND_TIMEOUT_SECONDS=2
failures=0
# pass/fail: set $result and count failures.
pass() { result=PASS; }
fail() { result=FAIL; failures=$((failures + 1)); }
# run LABEL WANT_RC VAR=VALUE...: run the script; leaves its output in /tmp/out and seconds in $took.
run() {
  label=$1 want=$2; shift 2; start=$(date +%s)
  if env "$@" sh /chart-files/temporal-prerequisites.sh >/tmp/out 2>&1; then rc=0; else rc=$?; fi
  took=$(( $(date +%s) - start ))
  if [ "$rc" = "$want" ]; then pass; else fail; fi
  printf "%-40s rc=%s want=%s %ss %s\n" "$label" "$rc" "$want" "$took" "$result"
  sed "s/^/    /" /tmp/out
}
# check LABEL COMMAND...: one extra assertion about the previous run.
check() {
  label=$1; shift
  if "$@"; then pass; else fail; fi
  printf "  %-38s %s\n" "$label" "$result"
}
run "verify, server not running"             1 TEMPORAL_NAMESPACE=nro MODE=verify TIMEOUT_SECONDS=3
temporal server start-dev --headless --log-level error --db-filename /tmp/dev.db >/tmp/dev.log 2>&1 &
ready=false
for attempt in $(seq 1 30); do
  if temporal --command-timeout 1s operator cluster health >/dev/null 2>&1; then ready=true; break; fi
  sleep 1
done
[ "$ready" = true ] || { cat /tmp/dev.log; exit 1; }
run "verify, namespace missing"              1 TEMPORAL_NAMESPACE=nro MODE=verify TIMEOUT_SECONDS=3
run "manage, fresh"                          0 TEMPORAL_NAMESPACE=nro MODE=manage
run "manage, rerun"                          0 TEMPORAL_NAMESPACE=nro MODE=manage
run "verify"                                 0 TEMPORAL_NAMESPACE=nro MODE=verify
# A state-like token in the description must not be read as the namespace state.
temporal operator namespace create -n conflict --description "NAMESPACE_STATE_DEPRECATED" >/dev/null
# Let the new namespace reach the frontend cache before adding attributes to it.
sleep 1.2
temporal operator search-attribute create -n conflict --name ClusterID --type Text >/dev/null
run "manage, type conflict"                  1 TEMPORAL_NAMESPACE=conflict MODE=manage
check "fails fast (under 10s)" [ "$took" -lt 10 ]
check "reports the conflicting type" grep -q "has different type" /tmp/out
# The rejected batch must add nothing: only ClusterID (Text) remains.
if list=$(temporal -n conflict -o json operator search-attribute list 2>&1); then
  custom=$(printf "%s\n" "$list" | sed -n "/customAttributes/,/}/p" | grep "\": \"" | tr -d " ")
else
  custom="list failed: $list"
fi
check "batch added no attributes" [ "$custom" = "\"ClusterID\":\"INDEXED_VALUE_TYPE_TEXT\"" ]
printf "%s\n" "$custom" | sed "s/^/    /"
# Add the other four so verify fails on the conflicting attribute, not an earlier missing one.
temporal operator search-attribute create -n conflict --name CreatedBy --type Keyword --name ScriptWorkflowName --type Keyword --name Hostname --type Keyword --name TenantUUID --type Keyword >/dev/null
run "verify, type conflict"                  1 TEMPORAL_NAMESPACE=conflict MODE=verify
run "verify, attributes missing (fresh)"     1 TEMPORAL_NAMESPACE=default MODE=verify
run "manage, existing default namespace"     0 TEMPORAL_NAMESPACE=default MODE=manage
run "invalid MODE"                           1 TEMPORAL_NAMESPACE=nro MODE=foo
printf "Smoke summary: %s failures\n" "$failures"
[ "$failures" -eq 0 ]
'
