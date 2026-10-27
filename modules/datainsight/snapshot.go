// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"context"
	"fmt"
	"regexp"
	"time"
)

const (
	snapshotBatchSize = 1000
	defaultMaxRows    = 10000
	// snapshotTimeout bounds a single table snapshot. A runaway SELECT would
	// hold a read lock on the PG table and could block concurrent DDL (e.g. a
	// migration applying an ALTER) on another pod.
	snapshotTimeout = 5 * time.Minute
)

var (
	validTableName = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

	// validOrderBy accepts a single column name with optional ASC/DESC.
	// Examples: "updated_at DESC", "fact_id", "id ASC".
	// Intentionally conservative to avoid SQL injection via the user-settable
	// snapshot_tables.order_by TOML field. Extend only with explicit
	// allowlist of additional tokens (NULLS FIRST/LAST, composite keys, ...).
	validOrderBy = regexp.MustCompile(`(?i)^[a-z_][a-z0-9_]*(\s+(asc|desc))?$`)
)

func snapshotSourceQuery(tableName string, maxRows int, orderBy string) string {
	query := fmt.Sprintf("SELECT * FROM public.%s", tableName)
	if orderBy != "" {
		query += " ORDER BY " + orderBy
	}
	if maxRows > 0 {
		query += fmt.Sprintf(" LIMIT %d", maxRows)
	}
	return query
}

// snapshotTable reads up to maxRows from public.<tableName> in PostgreSQL and
// ingests them to Databricks via Zerobus. Values are coerced by formatValue (see
// types.go). A direct caller can use maxRows <= 0 to omit LIMIT; configured
// targets resolve 0 to defaultMaxRows before reaching this helper. orderBy is
// used verbatim if non-empty after validation by ModuleConfig.Validate.
func (mod *Module) snapshotTable(ctx context.Context, tableName string, maxRows int, orderBy string, ingestClient *zerobusRESTClient, schemaMgr *schemaManager) (int, error) {
	// Bound the snapshot so a slow Databricks API can't wedge the activity.
	ctx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()

	colTypes, err := fetchPGColumnTypes(ctx, mod.pool, tableName)
	if err != nil {
		return 0, fmt.Errorf("fetch column types: %w", err)
	}

	rows, err := mod.pool.Query(ctx, snapshotSourceQuery(tableName, maxRows, orderBy))
	if err != nil {
		return 0, fmt.Errorf("query table %s: %w", tableName, err)
	}
	defer rows.Close()

	fieldDescs := rows.FieldDescriptions()
	colNames := make([]string, len(fieldDescs))
	for i, fd := range fieldDescs {
		colNames[i] = fd.Name
	}

	var batch []map[string]interface{}
	total := 0
	truncated := false

	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return total, fmt.Errorf("scan row: %w", err)
		}

		record := make(map[string]interface{}, len(values))
		for i, v := range values {
			record[colNames[i]] = formatValue(v)
		}
		batch = append(batch, record)

		if len(batch) >= snapshotBatchSize {
			if err := mod.ingestBatch(ctx, schemaMgr, ingestClient, tableName, batch, colTypes, &truncated); err != nil {
				return total, err
			}
			total += len(batch)
			batch = batch[:0]
		}
	}

	// rows.Next() returns false on both end-of-data AND iteration error
	// (network drop, query timeout, PG failover); rows.Err() is the only
	// way to distinguish the two. Without this check a transient mid-stream
	// failure would silently truncate the result.
	if err := rows.Err(); err != nil {
		return total, fmt.Errorf("iterate rows for %s: %w", tableName, err)
	}

	if len(batch) > 0 {
		if err := mod.ingestBatch(ctx, schemaMgr, ingestClient, tableName, batch, colTypes, &truncated); err != nil {
			return total, err
		}
		total += len(batch)
	}

	mod.logger.Info("snapshot completed", "table", tableName, "rows", total)
	return total, nil
}

func (mod *Module) ingestBatch(ctx context.Context, schemaMgr *schemaManager, ingestClient *zerobusRESTClient, table string, records []map[string]interface{}, colTypes map[string]string, truncated *bool) error {
	merged := mergeRecordKeys(records)
	newlyCreated, err := schemaMgr.ensureTableAndColumns(ctx, table, merged, colTypes)
	if err != nil {
		return fmt.Errorf("DDL failed for table %s: %w", table, err)
	}
	if !*truncated {
		*truncated = true
		// A brand new table is empty by definition — skip TRUNCATE to avoid a
		// known Delta edge case where truncating a freshly-created table
		// returns an error. For an existing table we rely on TRUNCATE to
		// clear stale rows so the snapshot is idempotent.
		if newlyCreated {
			mod.logger.Info("skipping truncate (table just created)", "table", table)
		} else {
			if _, err := schemaMgr.executeSQL(ctx, fmt.Sprintf("TRUNCATE TABLE %s", schemaMgr.fullTableName(table))); err != nil {
				return fmt.Errorf("truncate table %s: %w", table, err)
			}
			mod.logger.Info("truncated table before snapshot", "table", table)
		}
	}
	if err := ingestClient.IngestBatch(ctx, table, records); err != nil {
		return fmt.Errorf("ingest %s: %w", table, err)
	}
	return nil
}

// Empty args/result types are required by temporalutil.RegisterActivity's
// generic signature; the activity reads its work from mod.cfg.SnapshotTargets.
type (
	lakehouseSyncArgs   struct{}
	lakehouseSyncResult struct{}
)

// lakehouseSyncActivity runs one snapshot cycle over mod.cfg.SnapshotTargets:
// SELECT * from PG and ingest to Delta via Zerobus.
func (mod *Module) lakehouseSyncActivity(ctx context.Context, _ lakehouseSyncArgs) (*lakehouseSyncResult, error) {
	targets := mod.cfg.SnapshotTargets
	if len(targets) == 0 {
		mod.logger.Info("lakehouse sync: no snapshot_tables configured, nothing to do")
		return &lakehouseSyncResult{}, nil
	}

	cfg := mod.databricksConfigFromModule()
	sm, err := newSchemaManager(cfg, mod.cfg.DatabricksPAT, mod.logger)
	if err != nil {
		return nil, fmt.Errorf("create schema manager: %w", err)
	}
	ingestClient, err := newZerobusRESTClient(cfg, mod.cfg.DatabricksClientSecret, mod.logger)
	if err != nil {
		return nil, fmt.Errorf("create zerobus client: %w", err)
	}

	mod.logger.Info("lakehouse sync: starting", "tables", len(targets))
	for _, t := range targets {
		maxRows := t.MaxRows
		if maxRows == 0 {
			maxRows = defaultMaxRows
		}

		mod.logger.Info("lakehouse sync: syncing table", "table", t.Table, "max_rows", maxRows, "order_by", t.OrderBy)
		count, err := mod.snapshotTable(ctx, t.Table, maxRows, t.OrderBy, ingestClient, sm)
		if err != nil {
			// Don't fail the whole activity for one table — log and continue
			// so later tables in the list still get a chance to sync this cycle.
			mod.logger.Error("lakehouse sync: table failed", "table", t.Table, "error", err)
			continue
		}
		mod.logger.Info("lakehouse sync: table done", "table", t.Table, "rows", count)
	}
	mod.logger.Info("lakehouse sync: finished")
	return &lakehouseSyncResult{}, nil
}
