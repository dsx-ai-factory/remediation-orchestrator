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

// cdc_views.go — the v_bg_* dedup views: latest-per-key by (commit_lsn,
// change_index) with seed-below-stream tie-break, delete tombstones, and
// per-column TOAST-sentinel resolution.

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// bootstrapViews creates the v_bg_* dedup views.
func (c *cdcController) bootstrapViews(ctx context.Context) error {
	srcPool, err := c.srcQueryPool(ctx)
	if err != nil {
		return err
	}
	defer srcPool.Close()
	c.pool = srcPool

	tables, err := c.resolveTableList(ctx)
	if err != nil {
		return err
	}
	plans, err := c.buildPlans(ctx, tables)
	if err != nil {
		return err
	}
	sm, err := newSchemaManager(c.databricksConfig(), c.mc.DatabricksPAT, c.logger)
	if err != nil {
		return fmt.Errorf("schema manager: %w", err)
	}
	for _, p := range plans {
		if err = c.ensureView(ctx, sm, p); err != nil {
			return fmt.Errorf("ensure view for %s: %w", p.deltaTable, err)
		}
	}
	return nil
}

// ensureView (re)creates a table's current-state dedup view: latest row per key
// by (commit_lsn, change_index), seed losing ties, delete tombstones removed. A
// singleton table (no key) ranks globally so only the latest row survives.
//
// Tables with toastable STRING columns additionally resolve the unchanged-TOAST
// sentinel (cdcUnavailableValue): per column, an ignore-nulls last_value window
// over the key's history (ascending) finds the newest REAL value at or before
// each row — bottoming out at the seed row, which always carries full values.
// A struct wrapper distinguishes "genuinely NULL" (participates, v=NULL) from
// "sentinel" (skipped), so NULL writes are never resurrected.
func (c *cdcController) ensureView(ctx context.Context, sm *schemaManager, p *tablePlan) error {
	viewName := "v_bg_" + p.deltaTable
	full := func(t string) string {
		return fmt.Sprintf("`%s`.`%s`.`%s`", c.mc.DatabricksCatalog, c.deltaSchema(), t)
	}
	descOrder := fmt.Sprintf("%s DESC, %s DESC, %s ASC", cdcColCommitLSN, cdcColChangeIndex, cdcColIsSeed)
	ascOrder := fmt.Sprintf("%s ASC, %s ASC, %s DESC", cdcColCommitLSN, cdcColChangeIndex, cdcColIsSeed)

	partition := ""
	if len(p.keyCols) > 0 {
		parts := make([]string, len(p.keyCols))
		for i, col := range p.keyCols {
			parts[i] = "`" + col + "`"
		}
		partition = "PARTITION BY " + strings.Join(parts, ", ") + " "
	}
	overDesc := partition + "ORDER BY " + descOrder

	var sql string
	if len(p.toastableCols) == 0 {
		sql = fmt.Sprintf(`CREATE OR REPLACE VIEW %s AS
WITH ranked AS (
  SELECT *, ROW_NUMBER() OVER (%s) AS _cdc_rn
  FROM %s
)
SELECT * EXCEPT (%s, %s, %s, %s, _cdc_rn)
FROM ranked
WHERE _cdc_rn = 1 AND %s <> 'delete'`,
			full(viewName),
			overDesc,
			full(p.deltaTable),
			cdcColOp, cdcColCommitLSN, cdcColChangeIndex, cdcColIsSeed,
			cdcColOp)
	} else {
		resolvers := make([]string, 0, len(p.toastableCols))
		for _, tc := range p.toastableCols {
			resolvers = append(resolvers, fmt.Sprintf(
				"last_value(CASE WHEN `%[1]s` IS NULL THEN named_struct('v', CAST(NULL AS STRING)) WHEN `%[1]s` <> '%[2]s' THEN named_struct('v', `%[1]s`) END, true) OVER (%[3]sORDER BY %[4]s ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS `_cdc_res_%[1]s`",
				tc, cdcUnavailableValue, partition, ascOrder))
		}
		proj := make([]string, 0, len(p.srcCols))
		for _, col := range p.srcCols {
			if slices.Contains(p.toastableCols, col) {
				proj = append(proj, fmt.Sprintf(
					"CASE WHEN `%[1]s` = '%[2]s' THEN `_cdc_res_%[1]s`.v ELSE `%[1]s` END AS `%[1]s`",
					col, cdcUnavailableValue))
			} else {
				proj = append(proj, "`"+col+"`")
			}
		}
		sql = fmt.Sprintf(`CREATE OR REPLACE VIEW %s AS
WITH resolved AS (
  SELECT *, ROW_NUMBER() OVER (%s) AS _cdc_rn,
    %s
  FROM %s
)
SELECT %s
FROM resolved
WHERE _cdc_rn = 1 AND %s <> 'delete'`,
			full(viewName),
			overDesc,
			strings.Join(resolvers, ",\n    "),
			full(p.deltaTable),
			strings.Join(proj, ",\n  "),
			cdcColOp)
	}

	if _, err := sm.executeSQL(ctx, sql); err != nil {
		return err
	}
	c.logger.Info("ensured dedup view", slog.String("view", viewName),
		slog.String("key_kind", string(p.keyKind)), slog.Int("toastable_cols", len(p.toastableCols)))
	return nil
}
