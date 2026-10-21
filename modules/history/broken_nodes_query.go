// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/pgxutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// BrokenNodesQuery holds parameters for querying the broken nodes view.
type BrokenNodesQuery struct {
	// HostnameFilter restricts the hostnames matched by the query, supports
	// exact match, SLURM node list expressions, etc.
	HostnameFilter pgxutil.ColumnFilter
	// EventType is an exact match on the current status event_type.
	EventType string
	// Reason is a fuzzy (ILIKE) match on the entered_breakfix_reason tag.
	Reason string
	// ReasonMatchesNoReason controls whether empty-reason rows are included
	// when Reason is set. Set to true when the filter term is a substring
	// of "- no reason -".
	ReasonMatchesNoReason bool
	// Serial is a fuzzy (ILIKE) match on the most recent serial tag.
	Serial string

	SortBy         string // "hostname", "event_type", "occurred_at" (default)
	SortOrder      string // "ASC" or "DESC" (default)
	Page           int
	PageSize       int
	GroupBy        string // optional: column to GROUP BY
	GroupByPattern string // PostgreSQL regex for group key extraction (empty = exact match)
}

// BrokenNodeRow represents one broken node's current status with supplementary data.
type BrokenNodeRow struct {
	ID         int               `json:"id"`
	CreatedAt  time.Time         `json:"created_at"`
	OccurredAt time.Time         `json:"occurred_at"`
	Hostname   string            `json:"hostname"`
	WorkflowID string            `json:"workflow_id"`
	RunID      string            `json:"run_id"`
	EventType  string            `json:"event_type"`
	Tags       map[string]string `json:"tags"`
	BreakfixID int               `json:"breakfix_id"`
	ClusterID  string            `json:"cluster_id"`
	Reason     string            `json:"reason"`
	Serial     string            `json:"serial"`
}

// BrokenNodeGroupSummary holds a group value and its total row count.
type BrokenNodeGroupSummary struct {
	Value     string
	TotalRows int
}

// brokenNodesColumnMap maps UI column IDs to valid SQL column names in the broken_nodes CTE.
var brokenNodesColumnMap = map[string]string{
	"hostname":    "hostname",
	"event_type":  "event_type",
	"occurred_at": "occurred_at",
}

// brokenNodesCTE keeps overview filters and groups aligned with Monitor and
// Insights so intervening activity cannot hide an unresolved assignment.
const brokenNodesCTE = `
WITH RECURSIVE
latest_breakfix(cluster_id, hostname, breakfix_id) AS (
    (
        SELECT cluster_id, hostname, breakfix_id
        FROM node_history
        WHERE tenant_uuid = @tenant_uuid
          AND breakfix_id != 0
        ORDER BY cluster_id DESC, hostname DESC, breakfix_id DESC
        LIMIT 1
    )
    UNION ALL
    SELECT next_breakfix.cluster_id, next_breakfix.hostname, next_breakfix.breakfix_id
    FROM latest_breakfix AS previous_breakfix
    CROSS JOIN LATERAL (
        SELECT cluster_id, hostname, breakfix_id
        FROM node_history
        WHERE tenant_uuid = @tenant_uuid
          AND breakfix_id != 0
          AND (cluster_id, hostname) < (previous_breakfix.cluster_id, previous_breakfix.hostname)
        ORDER BY cluster_id DESC, hostname DESC, breakfix_id DESC
        LIMIT 1
    ) AS next_breakfix
),
open_breakfix AS (
    SELECT lb.breakfix_id
    FROM latest_breakfix lb
    WHERE NOT EXISTS (
        SELECT 1 FROM node_history nh
        WHERE nh.breakfix_id = lb.breakfix_id
        AND nh.tenant_uuid = @tenant_uuid
        AND nh.event_type = 'EXITED_BREAKFIX'
    )
),
newest_event AS (
    SELECT DISTINCT ON (nh.breakfix_id)
        nh.id, nh.created_at, nh.occurred_at, nh.hostname, nh.workflow_id,
        nh.run_id, nh.event_type, nh.tags, nh.breakfix_id, nh.cluster_id
    FROM node_history nh
    JOIN open_breakfix ob ON nh.breakfix_id = ob.breakfix_id
    WHERE nh.tenant_uuid = @tenant_uuid
    ORDER BY nh.breakfix_id, nh.occurred_at DESC, nh.id DESC
),
open_ticket_candidates AS (
    SELECT nh.id, nh.created_at, nh.occurred_at, nh.hostname, nh.workflow_id,
           nh.run_id, nh.event_type, nh.tags, nh.breakfix_id, nh.cluster_id,
           ROW_NUMBER() OVER (
               PARTITION BY nh.breakfix_id ORDER BY nh.occurred_at DESC, nh.id DESC
           ) AS rn
    FROM node_history nh
    JOIN newest_event ne ON nh.breakfix_id = ne.breakfix_id
    WHERE nh.tenant_uuid = @tenant_uuid
      AND ne.event_type != 'QUARANTINE'
      AND nh.event_type IN ('ASSIGNED_TO_ENGINEER', 'ASSIGNED_TO_OPERATOR', 'ASSIGNED_TO_PROVIDER')
      AND NOT (
          LOWER(COALESCE(nh.tags->>'resolved', '')) = 'true'
          OR (COALESCE(nh.tags->>'resolved', '') = '' AND LOWER(COALESCE(nh.tags->>'status', '')) = 'closed')
      )
      AND NOT EXISTS (
          SELECT 1 FROM node_history closed
          WHERE closed.breakfix_id = nh.breakfix_id
            AND closed.tenant_uuid = @tenant_uuid
            AND COALESCE(closed.tags->>'ticket', '') = COALESCE(nh.tags->>'ticket', '')
            AND (
                LOWER(COALESCE(closed.tags->>'resolved', '')) = 'true'
                OR (COALESCE(closed.tags->>'resolved', '') = '' AND LOWER(COALESCE(closed.tags->>'status', '')) = 'closed')
            )
            AND (closed.occurred_at, closed.id) > (nh.occurred_at, nh.id)
            AND closed.event_type IN ('ASSIGNED_TO_ENGINEER', 'ASSIGNED_TO_OPERATOR', 'ASSIGNED_TO_PROVIDER')
      )
),
current_status AS (
    SELECT
        COALESCE(otc.id, ne.id) AS id,
        COALESCE(otc.created_at, ne.created_at) AS created_at,
        COALESCE(otc.occurred_at, ne.occurred_at) AS occurred_at,
        COALESCE(otc.hostname, ne.hostname) AS hostname,
        COALESCE(otc.workflow_id, ne.workflow_id) AS workflow_id,
        COALESCE(otc.run_id, ne.run_id) AS run_id,
        COALESCE(otc.event_type, ne.event_type) AS event_type,
        COALESCE(otc.tags, ne.tags) AS tags,
        ne.breakfix_id,
        COALESCE(otc.cluster_id, ne.cluster_id) AS cluster_id
    FROM newest_event ne
    LEFT JOIN open_ticket_candidates otc ON ne.breakfix_id = otc.breakfix_id AND otc.rn = 1
),
breakfix_reason AS (
    SELECT DISTINCT ON (breakfix_id) breakfix_id, tags->>'reason' AS reason
    FROM node_history
    WHERE tenant_uuid = @tenant_uuid
      AND event_type = 'ENTERED_BREAKFIX'
      AND breakfix_id IN (SELECT breakfix_id FROM open_breakfix)
    ORDER BY breakfix_id, occurred_at ASC
),
breakfix_serial AS (
    SELECT DISTINCT ON (breakfix_id) breakfix_id, tags->>'serial' AS serial
    FROM node_history
    WHERE tenant_uuid = @tenant_uuid
      AND tags->>'serial' IS NOT NULL AND tags->>'serial' != ''
      AND breakfix_id IN (SELECT breakfix_id FROM open_breakfix)
    ORDER BY breakfix_id, occurred_at DESC
),
broken_nodes AS (
    SELECT cs.id, cs.created_at, cs.occurred_at, cs.hostname, cs.workflow_id,
           cs.run_id, cs.event_type, cs.tags, cs.breakfix_id, cs.cluster_id,
           COALESCE(TRIM(br.reason), '') AS reason,
           COALESCE(bs.serial, '') AS serial
    FROM current_status cs
    LEFT JOIN breakfix_reason br ON cs.breakfix_id = br.breakfix_id
    LEFT JOIN breakfix_serial bs ON cs.breakfix_id = bs.breakfix_id
)`

const (
	brokenNodesColumns = "id, created_at, occurred_at, hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id, reason, serial"
	brokenNodesSelect  = "SELECT " + brokenNodesColumns + " FROM broken_nodes"
)

func buildBrokenNodesWhere(q BrokenNodesQuery) (string, pgx.NamedArgs) {
	where := " WHERE 1=1"
	args := pgx.NamedArgs{}

	if q.HostnameFilter != nil {
		cond, hostnameArgs := q.HostnameFilter.SQLCondition("hostname", "hostname_filter")
		where += " AND " + cond
		maps.Copy(args, hostnameArgs)
	}

	if q.EventType != "" {
		where += " AND event_type = @event_type"
		args["event_type"] = q.EventType
	}

	if q.Reason != "" {
		if q.ReasonMatchesNoReason {
			where += " AND (LOWER(reason) LIKE @reason_pattern OR reason = '')"
		} else {
			where += " AND LOWER(reason) LIKE @reason_pattern"
		}
		args["reason_pattern"] = "%" + strings.ToLower(q.Reason) + "%"
	}

	if q.Serial != "" {
		where += " AND LOWER(serial) LIKE @serial_pattern"
		args["serial_pattern"] = "%" + strings.ToLower(q.Serial) + "%"
	}

	return where, args
}

func resolveBrokenNodesSort(q BrokenNodesQuery) (sortCol, sortDir string) {
	sortCol = "occurred_at"
	sortDir = "DESC"
	if col, ok := brokenNodesColumnMap[q.SortBy]; ok {
		sortCol = col
		sortDir = "ASC"
	}
	if strings.EqualFold(q.SortOrder, "DESC") {
		sortDir = "DESC"
	} else if strings.EqualFold(q.SortOrder, "ASC") {
		sortDir = "ASC"
	}
	return sortCol, sortDir
}

// BrokenNodesPage returns the total count and a page of broken node rows,
// with filtering, sorting, and pagination pushed to SQL.
func (mod *Module) BrokenNodesPage(ctx context.Context, q BrokenNodesQuery) (int, []*BrokenNodeRow, error) {
	where, args := buildBrokenNodesWhere(q)
	args["tenant_uuid"] = tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	sortCol, sortDir := resolveBrokenNodesSort(q)

	orderBy := fmt.Sprintf(" ORDER BY %s %s, id %s", sortCol, sortDir, sortDir)
	offset := (q.Page - 1) * q.PageSize
	limitClause := fmt.Sprintf(" LIMIT %d OFFSET %d", q.PageSize, offset)

	type brokenNodeRowWithCount struct {
		BrokenNodeRow
		TotalCount int `db:"total_count"`
	}

	query := brokenNodesCTE + "\nSELECT " + brokenNodesColumns +
		", COUNT(*) OVER() AS total_count FROM broken_nodes" + where + orderBy + limitClause
	pgxRows, err := mod.pool.Query(ctx, query, args)
	if err != nil {
		return 0, nil, fmt.Errorf("broken nodes page query: %w", err)
	}
	rowsWithCount, err := pgx.CollectRows(pgxRows, pgx.RowToStructByName[brokenNodeRowWithCount])
	if err != nil {
		return 0, nil, fmt.Errorf("broken nodes page collect: %w", err)
	}

	var totalCount int
	rows := make([]*BrokenNodeRow, len(rowsWithCount))
	for i := range rowsWithCount {
		if i == 0 {
			totalCount = rowsWithCount[i].TotalCount
		}
		rows[i] = &rowsWithCount[i].BrokenNodeRow
	}
	return totalCount, rows, nil
}

// BrokenNodesGroupedPage returns group summaries and a page of broken node rows
// sorted by (group ASC, user sort), with filtering and pagination in SQL.
func (mod *Module) BrokenNodesGroupedPage(ctx context.Context, q BrokenNodesQuery) ([]BrokenNodeGroupSummary, []*BrokenNodeRow, error) {
	groupCol, ok := brokenNodesColumnMap[q.GroupBy]
	if !ok {
		return nil, nil, fmt.Errorf("invalid group-by column: %s", q.GroupBy)
	}

	where, args := buildBrokenNodesWhere(q)
	args["tenant_uuid"] = tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	sortCol, sortDir := resolveBrokenNodesSort(q)

	groupExpr := groupCol
	if q.GroupByPattern != "" {
		groupExpr = fmt.Sprintf("COALESCE(SUBSTRING(%s FROM @group_pattern), %s)", groupCol, groupCol)
		args["group_pattern"] = q.GroupByPattern
	}

	orderBy := fmt.Sprintf(" ORDER BY %s ASC, %s %s, id %s", groupExpr, sortCol, sortDir, sortDir)
	offset := (q.Page - 1) * q.PageSize
	limitClause := fmt.Sprintf(" LIMIT %d OFFSET %d", q.PageSize, offset)

	var summaries []BrokenNodeGroupSummary
	var rows []*BrokenNodeRow
	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 2)

	go func() {
		defer wg.Done()
		query := brokenNodesCTE + fmt.Sprintf(
			"\nSELECT %s, COUNT(*) FROM broken_nodes%s GROUP BY %s ORDER BY %s ASC",
			groupExpr, where, groupExpr, groupExpr,
		)
		pgxRows, queryErr := mod.pool.Query(ctx, query, args)
		if queryErr != nil {
			errs <- fmt.Errorf("broken nodes group count: %w", queryErr)
			return
		}
		defer pgxRows.Close()
		for pgxRows.Next() {
			var gs BrokenNodeGroupSummary
			if scanErr := pgxRows.Scan(&gs.Value, &gs.TotalRows); scanErr != nil {
				errs <- fmt.Errorf("broken nodes group scan: %w", scanErr)
				return
			}
			summaries = append(summaries, gs)
		}
		if rowsErr := pgxRows.Err(); rowsErr != nil {
			errs <- fmt.Errorf("broken nodes group rows: %w", rowsErr)
		}
	}()

	go func() {
		defer wg.Done()
		query := brokenNodesCTE + "\n" + brokenNodesSelect + where + orderBy + limitClause
		pgxRows, queryErr := mod.pool.Query(ctx, query, args)
		if queryErr != nil {
			errs <- fmt.Errorf("broken nodes grouped page query: %w", queryErr)
			return
		}
		var collectErr error
		rows, collectErr = pgx.CollectRows(pgxRows, pgx.RowToAddrOfStructByName[BrokenNodeRow])
		if collectErr != nil {
			errs <- fmt.Errorf("broken nodes grouped page collect: %w", collectErr)
		}
	}()

	wg.Wait()
	close(errs)
	if firstErr := <-errs; firstErr != nil {
		return nil, nil, firstErr
	}
	return summaries, rows, nil
}

// EventsByBreakfixIDs returns all events for the given breakfix IDs, grouped by breakfix ID
// and ordered chronologically within each group. Used for timeline rendering.
func (mod *Module) EventsByBreakfixIDs(ctx context.Context, breakfixIDs []int) (map[int][]*NodeHistory, error) {
	if len(breakfixIDs) == 0 {
		return map[int][]*NodeHistory{}, nil
	}
	query := `SELECT id, created_at, occurred_at, hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id
		FROM node_history WHERE tenant_uuid = @tenant_uuid AND breakfix_id = ANY(@breakfix_ids) ORDER BY breakfix_id, occurred_at ASC`
	pgxRows, err := mod.pool.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid":  tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"breakfix_ids": breakfixIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("events by breakfix IDs query: %w", err)
	}
	records, err := pgx.CollectRows(pgxRows, pgx.RowToAddrOfStructByName[NodeHistory])
	if err != nil {
		return nil, fmt.Errorf("events by breakfix IDs collect: %w", err)
	}

	result := map[int][]*NodeHistory{}
	for _, rec := range records {
		result[rec.BreakfixID] = append(result[rec.BreakfixID], rec)
	}
	return result, nil
}
