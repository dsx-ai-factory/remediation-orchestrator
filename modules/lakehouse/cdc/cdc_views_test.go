// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

import (
	"strings"
	"testing"
)

const wantToastCurrentState = "WITH resolved AS (\n" +
	"  SELECT `tenant_uuid`,\n" +
	"    `id`,\n" +
	"    max_by(_cdc_op, named_struct('lsn', _cdc_commit_lsn, 'idx', _cdc_change_index, 'stream', NOT _cdc_is_seed)) AS _cdc_op,\n" +
	"    max_by(named_struct('v', `body`), named_struct('lsn', _cdc_commit_lsn, 'idx', _cdc_change_index, 'stream', NOT _cdc_is_seed)) FILTER (WHERE `body` IS NULL OR `body` <> '__cdc_unavailable__') AS `_cdc_res_body`,\n" +
	"    max_by(named_struct('v', `version`), named_struct('lsn', _cdc_commit_lsn, 'idx', _cdc_change_index, 'stream', NOT _cdc_is_seed)) AS `_cdc_res_version`\n" +
	"  FROM raw\n" +
	"  GROUP BY `tenant_uuid`, `id`\n" +
	")\n" +
	"SELECT `_cdc_res_body`.v AS `body`,\n" +
	"  `id`,\n" +
	"  `tenant_uuid`,\n" +
	"  `_cdc_res_version`.v AS `version`\n" +
	"FROM resolved\n" +
	"WHERE _cdc_op <> 'delete'"

func TestCurrentStateQueryToast(t *testing.T) {
	p := &tablePlan{
		keyCols:       []string{"tenant_uuid", "id"},
		srcCols:       []string{"body", "id", "tenant_uuid", "version"},
		toastableCols: []string{"body"},
	}
	if got := currentStateQuery(p, "raw"); got != wantToastCurrentState {
		t.Fatalf("current-state query:\n%s\nwant:\n%s", got, wantToastCurrentState)
	}
}

func TestCurrentStateQuerySingleton(t *testing.T) {
	p := &tablePlan{srcCols: []string{"body"}, toastableCols: []string{"body"}}
	got := currentStateQuery(p, "raw")
	if strings.Contains(got, "GROUP BY") || strings.Contains(got, "OVER (") {
		t.Fatalf("singleton must aggregate globally: %s", got)
	}
	// This predicate also suppresses the NULL operation of an empty aggregate.
	if !strings.HasSuffix(got, "FROM resolved\nWHERE _cdc_op <> 'delete'") {
		t.Fatalf("singleton must suppress deleted/empty states: %s", got)
	}
}

func TestCurrentStateQueryGroupingKeys(t *testing.T) {
	p := &tablePlan{
		keyCols:       []string{"tenant_uuid", "name`quoted"},
		srcCols:       []string{"name`quoted", "tenant_uuid"},
		toastableCols: []string{"name`quoted"},
	}
	got := currentStateQuery(p, "raw")
	for _, want := range []string{
		"GROUP BY `tenant_uuid`, `name``quoted`",
		"CASE WHEN `name``quoted` = '__cdc_unavailable__' THEN CAST(NULL AS STRING) ELSE `name``quoted` END AS `name``quoted`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "max_by(named_struct('v'") {
		t.Fatalf("grouping keys must not be aggregated, allowing predicate pushdown: %s", got)
	}
}

func TestCurrentStateQueryWithoutToast(t *testing.T) {
	for _, keys := range [][]string{nil, {"id"}} {
		p := &tablePlan{keyCols: keys, srcCols: []string{"id", "version"}}
		got := currentStateQuery(p, "raw")
		if strings.Contains(got, "max_by(") || !strings.Contains(got, "ROW_NUMBER() OVER (") {
			t.Fatalf("non-TOAST tables must retain the top-one path: %s", got)
		}
		if !strings.Contains(got, "ORDER BY _cdc_commit_lsn DESC, _cdc_change_index DESC, _cdc_is_seed ASC") ||
			!strings.HasSuffix(got, "WHERE _cdc_rn = 1 AND _cdc_op <> 'delete'") {
			t.Fatalf("latest row and tombstone semantics changed: %s", got)
		}
		if strings.Contains(got, "PARTITION BY") != (len(keys) > 0) {
			t.Fatalf("wrong singleton/keyed partition: %s", got)
		}
	}
}
