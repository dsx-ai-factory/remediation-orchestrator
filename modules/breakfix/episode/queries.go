// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package episode

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// CurrentBreakfixEvents returns the latest entered episode unless it has exited.
// It retains the legacy two-read behavior and does not return an older open episode.
func (s *Store) CurrentBreakfixEvents(ctx context.Context, hostname string) ([]*historysdk.Record, error) {
	if hostname == "" {
		return nil, errors.New("hostname cannot be empty")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.db.Query(ctx, `
		SELECT COALESCE(MAX(breakfix_id), 0)
		FROM node_history
		WHERE tenant_uuid = @tenant_uuid AND hostname = @hostname
		  AND event_type = @entered_breakfix AND breakfix_id != 0`, pgx.NamedArgs{
		"tenant_uuid":      tenantUUID,
		"hostname":         hostname,
		"entered_breakfix": ENTERED_BREAKFIX,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query current breakfix ID: %w", err)
	}
	breakfixID, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		return nil, fmt.Errorf("failed to collect current breakfix ID: %w", err)
	}
	if breakfixID == 0 {
		return []*historysdk.Record{}, nil
	}
	eventsByBreakfixID, err := s.EventsByBreakfixIDs(ctx, []int{breakfixID})
	if err != nil {
		return nil, err
	}
	events := eventsByBreakfixID[breakfixID]
	for _, event := range events {
		if event.EventType == EXITED_BREAKFIX {
			return []*historysdk.Record{}, nil
		}
	}
	return events, nil
}

// EventsByBreakfixIDs keeps timeline reads tenant scoped and ordered by episode, time, and ID.
func (s *Store) EventsByBreakfixIDs(ctx context.Context, breakfixIDs []int) (map[int][]*historysdk.Record, error) {
	if len(breakfixIDs) == 0 {
		return map[int][]*historysdk.Record{}, nil
	}
	query := `SELECT id, created_at, occurred_at, hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id
		FROM node_history WHERE tenant_uuid = @tenant_uuid AND breakfix_id = ANY(@breakfix_ids) ORDER BY breakfix_id, occurred_at ASC, id ASC`
	pgxRows, err := s.db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid":  tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"breakfix_ids": breakfixIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("events by breakfix IDs query: %w", err)
	}
	records, err := pgx.CollectRows(pgxRows, pgx.RowToAddrOfStructByName[historysdk.Record])
	if err != nil {
		return nil, fmt.Errorf("events by breakfix IDs collect: %w", err)
	}

	result := map[int][]*historysdk.Record{}
	for _, rec := range records {
		result[rec.BreakfixID] = append(result[rec.BreakfixID], rec)
	}
	return result, nil
}
