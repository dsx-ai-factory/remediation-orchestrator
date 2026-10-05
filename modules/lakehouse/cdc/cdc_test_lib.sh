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

# cdc_test_lib.sh — shared setup for the CDC test scripts (cdc_test_small.sh /
# cdc_test_all.sh): env/creds sourcing, connection defaults, and the query
# helpers (source Postgres via docker exec; Delta via the Databricks SQL
# Statement Execution API). Source this from a script; don't run it directly.
#
# Env overrides: PG_CONTAINER, PG_USER, PG_DB, CATALOG, SCHEMA, ENV_FILE.

# Optional creds file (Databricks token/URL exports); unset = the caller has
# already exported them. Sourced FIRST, then our vars — a creds file may
# export PG_USER for other tooling, so force the CDC source identity after.
: "${ENV_FILE:=}"
# shellcheck disable=SC1090
[ -n "$ENV_FILE" ] && source "$ENV_FILE" 2>/dev/null
PG_CONTAINER="${PG_CONTAINER:-maestro-maestro-postgresql-1}"
PG_USER=maestro
PG_DB=maestro
CATALOG="${CATALOG:-${DATABRICKS_CATALOG:?set CATALOG or DATABRICKS_CATALOG}}"
# Must match [modules.lakehouse] cdc_databricks_schema (local_config.toml) —
# the CDC pipeline is isolated in its own schema; stream_local_dev holds the
# old datainsight snapshot data and reconciling against it fails everything.
SCHEMA="${SCHEMA:-lakehouse_e2e}"
WH="$(echo "$DATABRICKS_HTTP_PATH" | sed 's#.*/##')"

pg() { docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_DB" -tA -c "$1"; }
delta() {
	curl -s -XPOST -H "Authorization: Bearer $DATABRICKS_TOKEN" \
		"$DATABRICKS_WORKSPACE_URL/api/2.0/sql/statements" \
		-d "{\"warehouse_id\":\"$WH\",\"catalog\":\"$CATALOG\",\"schema\":\"$SCHEMA\",\"wait_timeout\":\"50s\",\"statement\":\"$1\"}" |
		python3 -c 'import sys,json;d=json.load(sys.stdin);r=d.get("result",{}).get("data_array") or [];print("\n".join("\t".join(map(str,x)) for x in r))'
}
src_count() { pg "SELECT count(*) FROM public.$1"; }
delta_count() { delta "SELECT count(*) FROM v_bg_$1"; }
