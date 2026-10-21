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

func (c *cdcController) ensureView(ctx context.Context, sm *schemaManager, p *tablePlan) error {
	viewName := "v_bg_" + p.deltaTable
	full := func(t string) string {
		return fmt.Sprintf("`%s`.`%s`.`%s`", c.mc.DatabricksCatalog, c.deltaSchema(), t)
	}
	sql := "CREATE OR REPLACE VIEW " + full(viewName) + " AS\n" + currentStateQuery(p, full(p.deltaTable))
	if _, err := sm.executeSQL(ctx, sql); err != nil {
		return err
	}
	c.logger.Info("ensured dedup view", slog.String("view", viewName),
		slog.String("key_kind", string(p.keyKind)), slog.Int("toastable_cols", len(p.toastableCols)))
	return nil
}

// currentStateQuery aggregates TOAST histories before the shuffle instead of
// sorting every version twice to reconstruct states that will be discarded.
// Unfiltered aggregates still read all history; key predicates can push below
// GROUP BY, while predicates on mutable values must apply to the resolved state.
func currentStateQuery(p *tablePlan, table string) string {
	quote := func(col string) string { return "`" + strings.ReplaceAll(col, "`", "``") + "`" }
	keys := make([]string, len(p.keyCols))
	for i, col := range p.keyCols {
		keys[i] = quote(col)
	}
	if len(p.toastableCols) == 0 {
		// Without TOAST reconstruction the existing top-one window can prune
		// histories early; do not replace that path with a wider aggregation.
		partition := ""
		if len(keys) > 0 {
			partition = "PARTITION BY " + strings.Join(keys, ", ") + " "
		}
		return fmt.Sprintf(`WITH ranked AS (
  SELECT *, ROW_NUMBER() OVER (%sORDER BY %s DESC, %s DESC, %s ASC) AS _cdc_rn
  FROM %s
)
SELECT * EXCEPT (%s, %s, %s, %s, _cdc_rn)
FROM ranked
WHERE _cdc_rn = 1 AND %s <> 'delete'`,
			partition, cdcColCommitLSN, cdcColChangeIndex, cdcColIsSeed, table,
			cdcColOp, cdcColCommitLSN, cdcColChangeIndex, cdcColIsSeed, cdcColOp)
	}

	// CDC records always supply these ordering fields. Streamed records win
	// seed ties; replayed copies of the same position carry identical values.
	order := fmt.Sprintf("named_struct('lsn', %s, 'idx', %s, 'stream', NOT %s)",
		cdcColCommitLSN, cdcColChangeIndex, cdcColIsSeed)
	aggregates := slices.Clone(keys)
	aggregates = append(aggregates, fmt.Sprintf("max_by(%s, %s) AS %s", cdcColOp, order, cdcColOp))
	projection := make([]string, 0, len(p.srcCols))
	for _, col := range p.srcCols {
		name := quote(col)
		toastable := slices.Contains(p.toastableCols, col)
		if slices.Contains(p.keyCols, col) {
			// A key is constant within its group. Preserve the old view's NULL
			// result for an all-sentinel key without aggregating the grouping key.
			if toastable {
				projection = append(projection, fmt.Sprintf("CASE WHEN %s = '%s' THEN CAST(NULL AS STRING) ELSE %s END AS %s", name, cdcUnavailableValue, name, name))
			} else {
				projection = append(projection, name)
			}
			continue
		}
		filter := ""
		if toastable {
			filter = fmt.Sprintf(" FILTER (WHERE %s IS NULL OR %s <> '%s')", name, name, cdcUnavailableValue)
		}
		// The wrapper makes an explicit NULL a supplied value. Only the TOAST
		// sentinel is skipped; independently resolving fields supports updates
		// that supply different columns at different log positions.
		alias := quote("_cdc_res_" + col)
		aggregates = append(aggregates, fmt.Sprintf("max_by(named_struct('v', %s), %s)%s AS %s", name, order, filter, alias))
		projection = append(projection, fmt.Sprintf("%s.v AS %s", alias, name))
	}
	group := ""
	if len(keys) > 0 {
		group = "\n  GROUP BY " + strings.Join(keys, ", ")
	}
	// On an empty singleton table the global aggregates return NULL, so the
	// operation predicate also suppresses the otherwise artificial empty row.
	return fmt.Sprintf(`WITH resolved AS (
  SELECT %s
  FROM %s%s
)
SELECT %s
FROM resolved
WHERE %s <> 'delete'`, strings.Join(aggregates, ",\n    "), table, group,
		strings.Join(projection, ",\n  "), cdcColOp)
}
