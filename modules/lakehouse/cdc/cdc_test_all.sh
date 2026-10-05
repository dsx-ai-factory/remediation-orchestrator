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

# cdc_test_all.sh — reconcile ALL public tables: source Postgres row count vs the
# Delta v_bg_* current-state view, for every replicated table. Human-readable
# table + summary. Read-only (no mutations): it verifies the current replicated
# state matches the source. Uses one UNION query on each side (fast).
#
# (Seeding all 78 tables with valid data is impractical — FK/enum/not-null
# constraints — so this reconciles current state rather than driving writes; use
# cdc_test_small.sh to exercise live INSERT/UPDATE/DELETE.)
#
# Env overrides: PG_CONTAINER, PG_USER, PG_DB, CATALOG, SCHEMA, ENV_FILE.
set -uo pipefail

# shellcheck disable=SC1091
source "$(dirname "${BASH_SOURCE[0]}")/cdc_test_lib.sh"

echo "### CDC all-tables reconciliation: source Postgres vs Delta v_bg_* ###"

echo ">> [1] discover public tables"
mapfile -t TABLES < <(pg "SELECT table_name FROM information_schema.tables
                          WHERE table_schema='public' AND table_type='BASE TABLE' ORDER BY 1")
echo "   ${#TABLES[@]} tables"

echo ">> [2] source counts (one query)"
src_sql=""
for t in "${TABLES[@]}"; do src_sql+="SELECT '$t' AS t, count(*) AS n FROM public.$t UNION ALL "; done
src_sql="${src_sql% UNION ALL }"
declare -A SRC
while IFS='|' read -r t n; do [ -n "$t" ] && SRC["$t"]="$n"; done < <(pg "$src_sql")

echo ">> [3] Delta v_bg_* counts (one query)"
dlt_sql=""
for t in "${TABLES[@]}"; do dlt_sql+="SELECT '$t' AS t, count(*) AS n FROM v_bg_$t UNION ALL "; done
dlt_sql="${dlt_sql% UNION ALL }"
declare -A DLT
while IFS=$'\t' read -r t n; do [ -n "$t" ] && DLT["$t"]="$n"; done < <(delta "$dlt_sql")

echo ">> [4] diff (only non-empty or mismatched tables shown; empties summarized)"
printf "   %-38s %10s %10s   %s\n" TABLE SOURCE DELTA STATUS
mism=0
match=0
empty=0
for t in "${TABLES[@]}"; do
	s="${SRC[$t]:-0}"
	d="${DLT[$t]:-MISSING}"
	if [ "$s" = "$d" ]; then
		if [ "$s" = 0 ]; then empty=$((empty + 1)); else
			match=$((match + 1))
			printf "   %-38s %10s %10s   %s\n" "$t" "$s" "$d" "OK"
		fi
	else
		mism=$((mism + 1))
		printf "   %-38s %10s %10s   %s\n" "$t" "$s" "$d" "MISMATCH"
	fi
done

echo
echo "### SUMMARY: ${#TABLES[@]} tables — $match match(non-empty), $empty empty(0=0), $mism MISMATCH ###"
[ "$mism" = 0 ] && echo "### RESULT: PASS ###" || echo "### RESULT: FAIL ($mism mismatched) ###"
exit "$mism"
