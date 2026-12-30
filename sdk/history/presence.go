// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type transactionBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// NodePresence summarises one host's census record: when the fleet first
// learned it existed, and whether its most recent event was an arrival or a
// departure.
type NodePresence struct {
	Hostname   string     `db:"hostname"`
	FirstSeen  *time.Time `db:"first_seen"`
	LastSeen   *time.Time `db:"last_seen"`
	LastUnseen *time.Time `db:"last_unseen"`
}

// Departed reports whether the host's last census event was a departure, and
// when it left.
//
// The latest SEEN and UNSEEN timestamps determine current presence: an older
// departure cannot hide a later return, and equal timestamps favor SEEN.
func (p NodePresence) Departed() (time.Time, bool) {
	if p.LastUnseen == nil {
		return time.Time{}, false
	}
	if p.LastSeen != nil && !p.LastUnseen.After(*p.LastSeen) {
		return time.Time{}, false
	}
	return *p.LastUnseen, true
}

// NodePresences returns the census record for every host: first arrival, and
// the latest arrival and departure.
//
// Aggregation avoids loading intermediate transitions while retaining departed
// hosts and hosts whose arrival records have been pruned.
func (s *Store) NodePresences(ctx context.Context) ([]NodePresence, error) {
	return s.nodePresences(ctx, "")
}

// nodePresences is the shared census read behind NodePresences and KnownHosts,
// so the SEEN/UNSEEN alternation rule is expressed in exactly one place.
func (s *Store) nodePresences(ctx context.Context, clusterID string) ([]NodePresence, error) {
	queryArgs := pgx.NamedArgs{
		"tenant_uuid":       tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"event_type_seen":   SEEN,
		"event_type_unseen": UNSEEN,
	}
	clusterIDCondition := ""
	if clusterID != "" {
		clusterIDCondition = " AND cluster_id = @cluster_id"
		queryArgs["cluster_id"] = clusterID
	}
	query := `SELECT hostname,
			MIN(occurred_at) FILTER (WHERE event_type = @event_type_seen) AS first_seen,
			MAX(occurred_at) FILTER (WHERE event_type = @event_type_seen) AS last_seen,
			MAX(occurred_at) FILTER (WHERE event_type = @event_type_unseen) AS last_unseen
		FROM node_history
		WHERE tenant_uuid = @tenant_uuid AND event_type IN ( @event_type_seen, @event_type_unseen )` + clusterIDCondition +
		` GROUP BY hostname
		ORDER BY hostname`

	rows, queryErr := s.db.Query(ctx, query, queryArgs)
	if queryErr != nil {
		return nil, fmt.Errorf("failed to execute query: %w", queryErr)
	}
	defer rows.Close()

	presences, collectErr := pgx.CollectRows(rows, pgx.RowToStructByName[NodePresence])
	if collectErr != nil {
		return nil, fmt.Errorf("failed to collect node presence rows: %w", collectErr)
	}
	return presences, nil
}

// KnownHosts returns the hostnames currently present in a cluster: those whose
// latest census event is an arrival rather than a departure. If clusterID is
// empty the result covers every hostname in the context tenant. The
// result is sorted alphabetically.
func (s *Store) KnownHosts(ctx context.Context, clusterID string) (hostnames []string, err error) {
	presences, err := s.nodePresences(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, presence := range presences {
		if presence.FirstSeen == nil {
			continue
		}
		if _, departed := presence.Departed(); departed {
			continue
		}
		result = append(result, presence.Hostname)
	}
	sort.Strings(result)
	return result, nil
}

// RecordSeenNodes reconciles a complete snapshot with the stored census. New or
// returning hosts get SEEN; missing known hosts get UNSEEN. Unchanged snapshots
// write nothing, and an empty snapshot marks every known host in scope unseen.
// Writes commit atomically and carry workflow provenance without a repair episode.
// Concurrent calls are not serialized; callers must coordinate snapshot writers.
func (s *Store) RecordSeenNodes(ctx context.Context, workflowID string, runID string, clusterID string, hostnames []string) (countSeen int, countUnseen int, err error) {
	presences, err := s.nodePresences(ctx, clusterID)
	if err != nil {
		return countSeen, countUnseen, fmt.Errorf("failed to get known hosts: %w", err)
	}
	// PostgreSQL now() is fixed across a caller's transaction. Order snapshots
	// strictly after prior events at PostgreSQL's microsecond precision instead.
	observedAt := time.Now().UTC().Truncate(time.Microsecond)
	isAlreadyKnown := make(map[string]bool, len(presences))
	for _, presence := range presences {
		for _, previous := range []*time.Time{presence.LastSeen, presence.LastUnseen} {
			if previous != nil && !observedAt.After(*previous) {
				observedAt = previous.Add(time.Microsecond)
			}
		}
		if _, departed := presence.Departed(); presence.FirstSeen != nil && !departed {
			isAlreadyKnown[presence.Hostname] = true
		}
	}
	records := []*Record{}

	// Add SEEN events
	isJustSeen := map[string]bool{}
	for _, hostname := range hostnames {
		isJustSeen[hostname] = true
		if isAlreadyKnown[hostname] {
			// Skip adding a new SEEN event if the node is already known to exist
			continue
		}
		records = append(records, &Record{
			ClusterID:  clusterID,
			Hostname:   hostname,
			WorkflowID: workflowID,
			RunID:      runID,
			EventType:  SEEN,
			OccurredAt: observedAt,
		})
		countSeen++
	}

	// Add UNSEEN events
	for hostname := range isAlreadyKnown {
		if isJustSeen[hostname] {
			continue
		}
		// A known host is not seen now, so add an UNSEEN event
		records = append(records, &Record{
			ClusterID:  clusterID,
			Hostname:   hostname,
			WorkflowID: workflowID,
			RunID:      runID,
			EventType:  UNSEEN,
			OccurredAt: observedAt,
		})
		countUnseen++
	}

	err = s.appendPresenceRecords(ctx, records)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to insert SEEN and UNSEEN event: %w", err)
	}

	return countSeen, countUnseen, nil
}

// Snapshot changes commit together; a supplied transaction keeps ownership of its commit.
func (s *Store) appendPresenceRecords(ctx context.Context, records []*Record) error {
	if len(records) == 0 {
		return nil
	}
	beginner, ok := s.db.(transactionBeginner)
	if !ok {
		return fmt.Errorf("recording node presence requires transaction support")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	store := *s
	store.db = tx
	for _, record := range records {
		if _, err := store.Append(ctx, record); err != nil {
			return fmt.Errorf("failed to insert history for node %s: %w", record.Hostname, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}
