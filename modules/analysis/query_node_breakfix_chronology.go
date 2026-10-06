// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

type nodeBreakfixChronologyArgs struct {
	NodeID       string
	Limit        int
	LookbackDays int
	Now          time.Time
}

type nodeBreakfixChronologyResult struct {
	Result map[string]any
}

type nodeBreakfixChronologyRow struct {
	BreakfixID int
	Entered    nodeBreakfixHistoryEvent
	Exited     *nodeBreakfixHistoryEvent
}

type nodeBreakfixHistoryEvent struct {
	WorkflowID string
	RunID      string
	OccurredAt time.Time
	EventType  string
	Tags       map[string]any
}

func (mod *Module) queryNodeBreakfixChronologyActivity(ctx context.Context, args nodeBreakfixChronologyArgs) (*nodeBreakfixChronologyResult, error) {
	args = normalizeNodeBreakfixChronologyArgs(args)
	rows, err := mod.loadNodeBreakfixChronology(ctx, args)
	if err != nil {
		return nil, err
	}
	return &nodeBreakfixChronologyResult{Result: nodeBreakfixChronologyQueryResult(args, rows)}, nil
}

func (mod *Module) loadNodeBreakfixChronology(ctx context.Context, args nodeBreakfixChronologyArgs) ([]nodeBreakfixChronologyRow, error) {
	if mod.dbPool == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}
	args = normalizeNodeBreakfixChronologyArgs(args)
	if args.NodeID == "" {
		return nil, fmt.Errorf("node_id is required")
	}

	rows, err := mod.dbPool.Query(ctx, `
		WITH distinct_entries AS (
			SELECT DISTINCT ON (breakfix_id)
				id,
				breakfix_id,
				workflow_id,
				run_id,
				occurred_at,
				COALESCE(tags, '{}'::jsonb)::text AS tags
			FROM node_history
			WHERE tenant_uuid = @tenant_uuid
			  AND hostname = @node_id
			  AND event_type = @entered_breakfix
			  AND occurred_at >= @from_time
			ORDER BY breakfix_id, occurred_at DESC, id DESC
		),
		recent_entries AS (
			SELECT
				id,
				breakfix_id,
				workflow_id,
				run_id,
				occurred_at,
				tags
			FROM distinct_entries
			ORDER BY occurred_at DESC, id DESC
			LIMIT @limit
		),
		first_exits AS (
			SELECT DISTINCT ON (breakfix_id)
				breakfix_id,
				workflow_id,
				run_id,
				occurred_at,
				COALESCE(tags, '{}'::jsonb)::text AS tags
			FROM node_history
			WHERE tenant_uuid = @tenant_uuid
			  AND hostname = @node_id
			  AND event_type = @exited_breakfix
			  AND breakfix_id IN (SELECT breakfix_id FROM recent_entries)
			ORDER BY breakfix_id, occurred_at ASC, id ASC
		)
		SELECT
			entry.breakfix_id,
			entry.workflow_id,
			entry.run_id,
			entry.occurred_at,
			entry.tags,
			first_exit.workflow_id,
			first_exit.run_id,
			first_exit.occurred_at,
			first_exit.tags
		FROM recent_entries entry
		LEFT JOIN first_exits first_exit USING (breakfix_id)
		ORDER BY entry.occurred_at ASC, entry.id ASC
	`, tenantWorkflowArgs(ctx, pgx.NamedArgs{
		"node_id":          args.NodeID,
		"from_time":        args.Now.Add(-time.Duration(args.LookbackDays) * 24 * time.Hour),
		"limit":            args.Limit,
		"entered_breakfix": history.ENTERED_BREAKFIX,
		"exited_breakfix":  history.EXITED_BREAKFIX,
	}))
	if err != nil {
		return nil, fmt.Errorf("query node breakfix chronology: %w", err)
	}
	defer rows.Close()

	out := make([]nodeBreakfixChronologyRow, 0, args.Limit)
	for rows.Next() {
		var row nodeBreakfixChronologyRow
		var enteredTags string
		var exitedWorkflowID, exitedRunID, exitedTags *string
		var exitedAt *time.Time
		scanErr := rows.Scan(
			&row.BreakfixID,
			&row.Entered.WorkflowID,
			&row.Entered.RunID,
			&row.Entered.OccurredAt,
			&enteredTags,
			&exitedWorkflowID,
			&exitedRunID,
			&exitedAt,
			&exitedTags,
		)
		if scanErr != nil {
			return nil, fmt.Errorf("scan node breakfix chronology: %w", scanErr)
		}
		row.Entered.EventType = history.ENTERED_BREAKFIX
		row.Entered.Tags, err = parseHistoryTags(enteredTags)
		if err != nil {
			return nil, fmt.Errorf("parse ENTERED_BREAKFIX tags for breakfix %d: %w", row.BreakfixID, err)
		}
		if exitedAt != nil {
			exited := nodeBreakfixHistoryEvent{
				EventType:  history.EXITED_BREAKFIX,
				OccurredAt: *exitedAt,
				Tags:       map[string]any{},
			}
			if exitedWorkflowID != nil {
				exited.WorkflowID = *exitedWorkflowID
			}
			if exitedRunID != nil {
				exited.RunID = *exitedRunID
			}
			if exitedTags != nil {
				exited.Tags, err = parseHistoryTags(*exitedTags)
				if err != nil {
					return nil, fmt.Errorf("parse EXITED_BREAKFIX tags for breakfix %d: %w", row.BreakfixID, err)
				}
			}
			row.Exited = &exited
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate node breakfix chronology: %w", err)
	}
	return out, nil
}

func normalizeNodeBreakfixChronologyArgs(args nodeBreakfixChronologyArgs) nodeBreakfixChronologyArgs {
	historyArgs := normalizeNodeWorkflowHistoryArgs(nodeWorkflowHistoryArgs{
		NodeID:       args.NodeID,
		Limit:        args.Limit,
		LookbackDays: args.LookbackDays,
		Now:          args.Now,
	})
	args.NodeID = historyArgs.NodeID
	args.Limit = historyArgs.Limit
	args.LookbackDays = historyArgs.LookbackDays
	args.Now = historyArgs.Now
	return args
}

func nodeBreakfixChronologyQueryResult(args nodeBreakfixChronologyArgs, rows []nodeBreakfixChronologyRow) map[string]any {
	return map[string]any{
		"node_id":       args.NodeID,
		"limit":         args.Limit,
		"lookback_days": args.LookbackDays,
		"entry_count":   len(rows),
		"chronology":    projectBreakfixChronology(rows),
	}
}

func projectBreakfixChronology(rows []nodeBreakfixChronologyRow) map[string]any {
	entries := make([]any, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, breakfixChronologyRow(row))
	}
	return map[string]any{
		"basis":   "node_history ENTERED_BREAKFIX and EXITED_BREAKFIX rows in chronological order",
		"entries": entries,
	}
}

func breakfixChronologyRow(row nodeBreakfixChronologyRow) map[string]any {
	out := map[string]any{
		"breakfix_id": row.BreakfixID,
		"entered":     breakfixHistoryEventRow(row.Entered),
		"exited":      nil,
	}
	if row.Exited != nil {
		out["exited"] = breakfixHistoryEventRow(*row.Exited)
	}
	return out
}

func breakfixHistoryEventRow(event nodeBreakfixHistoryEvent) map[string]any {
	return map[string]any{
		"event_type":  event.EventType,
		"workflow_id": nullableString(event.WorkflowID),
		"run_id":      nullableString(event.RunID),
		"occurred_at": event.OccurredAt.UTC().Format(time.RFC3339),
		"tags":        event.Tags,
	}
}

func parseHistoryTags(value string) (map[string]any, error) {
	out := map[string]any{}
	if strings.TrimSpace(value) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(value), &out); err != nil {
		return nil, fmt.Errorf("parse node history tags JSON: %w", err)
	}
	return out, nil
}
