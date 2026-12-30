// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const distinctTagKeysLookback = 30 * 24 * time.Hour

// Delete removes one event in the context tenant. It does not enforce repair integrity.
func (s *Store) Delete(ctx context.Context, id int) (err error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = s.db.Exec(ctx, "DELETE FROM node_history WHERE id=@id AND tenant_uuid=@tenant_uuid", pgx.NamedArgs{
		"id": id, "tenant_uuid": tenantUUID,
	})
	if err != nil {
		return fmt.Errorf("failed to delete history event: %w", err)
	}
	return nil
}

// SetTagValues merges tags into an event in the context tenant.
func (s *Store) SetTagValues(ctx context.Context, id int, tagValues map[string]string) (err error) {
	if len(tagValues) == 0 {
		return nil
	}
	m, err := json.Marshal(tagValues)
	if err != nil {
		return err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = s.db.Exec(ctx, `UPDATE node_history SET tags = tags || @tags::jsonb WHERE id=@id AND tenant_uuid=@tenant_uuid`, pgx.NamedArgs{
		"tags": string(m), "id": id, "tenant_uuid": tenantUUID,
	})
	if err != nil {
		return fmt.Errorf("failed to set history event tags: %w", err)
	}
	return nil
}

// SetOccurredAt changes an event timestamp without enforcing repair ordering.
func (s *Store) SetOccurredAt(ctx context.Context, id int, occurredAt time.Time) (err error) {
	if occurredAt.IsZero() {
		return errors.New("zero time can't be set")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = s.db.Exec(ctx, `UPDATE node_history SET occurred_at=@occurred_at WHERE id=@id AND tenant_uuid=@tenant_uuid`, pgx.NamedArgs{
		"occurred_at": occurredAt, "id": id, "tenant_uuid": tenantUUID,
	})
	if err != nil {
		return fmt.Errorf("failed to set history event occurrence time: %w", err)
	}
	return nil
}

// LastEventsByType returns the latest event per hostname/type in the context tenant.
// Equal timestamps are ordered by event ID; hosts without matches are omitted.
func (s *Store) LastEventsByType(ctx context.Context, hostnames []string, eventTypes []string) (map[string]map[string]*Record, error) {
	if len(hostnames) == 0 {
		return map[string]map[string]*Record{}, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT ON (hostname, event_type)
			id, created_at, occurred_at, hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id
		FROM node_history
		WHERE tenant_uuid = @tenant_uuid
		  AND hostname = ANY(@hostnames)
		  AND event_type = ANY(@event_types)
		ORDER BY hostname, event_type, occurred_at DESC, id DESC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"hostnames":   hostnames,
			"event_types": eventTypes,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to get last events for %d hostnames: %w", len(hostnames), err)
	}
	defer rows.Close()

	records, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[Record])
	if err != nil {
		return nil, fmt.Errorf("failed to collect last events: %w", err)
	}
	result := make(map[string]map[string]*Record, len(hostnames))
	for _, record := range records {
		byType, ok := result[record.Hostname]
		if !ok {
			byType = make(map[string]*Record, len(eventTypes))
			result[record.Hostname] = byType
		}
		byType[record.EventType] = record
	}
	return result, nil
}

// TotalCount returns the number of events in the context tenant.
func (s *Store) TotalCount(ctx context.Context) (totalCount int, err error) {
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM node_history WHERE tenant_uuid = @tenant_uuid`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	})
	if err != nil {
		return 0, fmt.Errorf("failed to get total event count: %w", err)
	}
	totalCount, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		return 0, fmt.Errorf("failed to get total event count: %w", err)
	}
	return totalCount, nil
}

// DistinctEventTypes returns event types stored for the context tenant.
func (s *Store) DistinctEventTypes(ctx context.Context) (states []string, err error) {
	rows, err := s.db.Query(ctx, `
		SELECT candidate.event_type
		FROM unnest(enum_range(NULL::node_history_event_type)) AS candidate(event_type)
		WHERE EXISTS (
			SELECT 1
			FROM node_history
			WHERE tenant_uuid = @tenant_uuid
			  AND event_type = candidate.event_type
		)`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// DistinctTagKeys returns tag keys used in the past thirty days for the context tenant.
func (s *Store) DistinctTagKeys(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT jsonb_object_keys(tags) FROM node_history WHERE tenant_uuid = @tenant_uuid AND occurred_at >= @since AND tags IS NOT NULL AND tags != '{}' ORDER BY 1`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"since":       time.Now().Add(-distinctTagKeysLookback).UTC(),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query distinct tag keys: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
