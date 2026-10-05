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

# cdc_test_small.sh — end-to-end CDC check on 2 tables (one PK, one no-PK).
#
# Drives live changes on the source Postgres, waits for CDC to propagate, then
# diffs source vs the Delta v_bg_* current-state view (row counts + PK id-set),
# printing a human-readable PASS/FAIL. Requires CDC running with
# these two tables in scope (all-tables mode, or cdc_source_tables including them).
#
# Env overrides: PG_CONTAINER, PG_USER, PG_DB, CATALOG, SCHEMA, ENV_FILE, TIMEOUT.
set -uo pipefail

# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/cdc_test_lib.sh"
TIMEOUT="${TIMEOUT:-90}"
PK_TABLE="node_history"             # a PK table with data
NOPK_TABLE="slurm_nodes_partitions" # a no-PK table (dedup via REPLICA IDENTITY FULL)

echo "### CDC small end-to-end test — $PK_TABLE (PK) + $NOPK_TABLE (no-PK) ###"

echo ">> [1] drive live changes on the source"
STAMP="$(date +%s)"
pg "INSERT INTO $PK_TABLE (hostname,workflow_id,event_type,cluster_id)
    SELECT 'small-$STAMP-'||g,'wf','ENTERED_BREAKFIX','cw-demo' FROM generate_series(1,3) g;" >/dev/null
UPD_ID="$(pg "SELECT id FROM $PK_TABLE WHERE hostname='small-$STAMP-1'")"
pg "UPDATE $PK_TABLE SET hostname='small-$STAMP-updated' WHERE id=$UPD_ID;" >/dev/null
DEL_ID="$(pg "SELECT id FROM $PK_TABLE WHERE hostname='small-$STAMP-3'")"
pg "DELETE FROM $PK_TABLE WHERE id=$DEL_ID;" >/dev/null
echo "   $PK_TABLE: +3 insert, update id=$UPD_ID, delete id=$DEL_ID"
pg "UPDATE $NOPK_TABLE SET updated_at=now()
    WHERE ctid = (SELECT ctid FROM $NOPK_TABLE LIMIT 1);" >/dev/null
echo "   $NOPK_TABLE: 1 update (non-key column)"

echo ">> [2] wait for CDC to converge (source count == Delta count), timeout ${TIMEOUT}s"
T0="$(date +%s)"
for t in "$PK_TABLE" "$NOPK_TABLE"; do
	while :; do
		s="$(src_count "$t")"
		d="$(delta_count "$t")"
		if [ "$s" = "$d" ]; then
			echo "   $t converged at $s rows"
			break
		fi
		if [ $(($(date +%s) - T0)) -gt "$TIMEOUT" ]; then
			echo "   $t TIMEOUT: source=$s delta=$d"
			break
		fi
		sleep 3
	done
done

echo ">> [3] count diff (source vs Delta v_bg_*)"
printf "   %-26s %10s %10s   %s\n" TABLE SOURCE DELTA STATUS
fail=0
for t in "$PK_TABLE" "$NOPK_TABLE"; do
	s="$(src_count "$t")"
	d="$(delta_count "$t")"
	if [ "$s" = "$d" ]; then st="OK"; else
		st="MISMATCH (Δ=$((d - s)))"
		fail=1
	fi
	printf "   %-26s %10s %10s   %s\n" "$t" "$s" "$d" "$st"
done

echo ">> [4] PK id-set diff on $PK_TABLE (should be empty both ways)"
pg "SELECT id FROM $PK_TABLE ORDER BY id" | sort -n >/tmp/cdc_src_ids.txt
delta "SELECT id FROM v_bg_$PK_TABLE ORDER BY id" | sort -n >/tmp/cdc_delta_ids.txt
only_src="$(comm -23 /tmp/cdc_src_ids.txt /tmp/cdc_delta_ids.txt)"
only_dlt="$(comm -13 /tmp/cdc_src_ids.txt /tmp/cdc_delta_ids.txt)"
n_src="$(printf '%s' "$only_src" | grep -c . || true)"
n_dlt="$(printf '%s' "$only_dlt" | grep -c . || true)"
echo "   ids in source but NOT Delta: $n_src ${only_src:+-> $(echo $only_src | tr '\n' ' ')}"
echo "   ids in Delta but NOT source: $n_dlt ${only_dlt:+-> $(echo $only_dlt | tr '\n' ' ')}"
[ "$n_src" = 0 ] && [ "$n_dlt" = 0 ] || fail=1

echo
if [ "$fail" = 0 ]; then echo "### RESULT: PASS — source and Delta match ###"; else echo "### RESULT: FAIL — see mismatches above ###"; fi
exit "$fail"
