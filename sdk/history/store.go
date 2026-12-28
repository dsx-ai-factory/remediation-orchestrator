// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type database interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Store shares node-event persistence and presence tracking without owning
// repair lifecycle transitions, metrics, or workflow registration.
type Store struct {
	db       database
	onAppend func(context.Context, *Record)
}

// NewStore accepts a pgx pool or transaction. A transaction-backed store lets a
// caller commit an event together with its own domain changes. The caller owns
// the transaction's commit and rollback.
func NewStore(db database, opts ...StoreOption) *Store {
	store := &Store{db: db}
	for _, opt := range opts {
		opt(store)
	}
	return store
}

// StoreOption configures persistence observers without registering runtime services.
type StoreOption func(*Store)

// WithAppendObserver observes write attempts, including failures and rolled-back
// writes, so legacy adapters can preserve metrics. It must not modify the record
// or perform required bookkeeping.
func WithAppendObserver(observer func(context.Context, *Record)) StoreOption {
	return func(store *Store) { store.onAppend = observer }
}

// Append stores the supplied episode association verbatim, including zero for
// an unassociated event. It never allocates an episode or infers one by hostname.
// ID is database-generated; zero timestamps use database time. The returned
// record contains stored metadata without modifying the input.
// Event types must already exist in the database enum.
func (s *Store) Append(ctx context.Context, record *Record) (*Record, error) {
	if record == nil {
		return nil, fmt.Errorf("history record is required")
	}
	if s.onAppend != nil {
		s.onAppend(ctx, record)
	}

	tags := record.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	rows, err := s.db.Query(ctx, `
		INSERT INTO node_history (
			hostname, workflow_id, run_id, event_type, tags, created_at, occurred_at,
			breakfix_id, cluster_id, tenant_uuid
		) VALUES (
			@hostname, @workflow_id, @run_id, @event_type, @tags,
			COALESCE(@created_at, now()), COALESCE(@occurred_at, now()),
			@breakfix_id, @cluster_id, @tenant_uuid
		)
		RETURNING id, created_at, occurred_at, hostname, workflow_id, run_id,
			event_type, tags, breakfix_id, cluster_id`, pgx.NamedArgs{
		"hostname": record.Hostname, "workflow_id": record.WorkflowID,
		"run_id": record.RunID, "event_type": record.EventType, "tags": tags,
		"created_at":  sql.NullTime{Time: record.CreatedAt, Valid: !record.CreatedAt.IsZero()},
		"occurred_at": sql.NullTime{Time: record.OccurredAt, Valid: !record.OccurredAt.IsZero()},
		"breakfix_id": record.BreakfixID, "cluster_id": record.ClusterID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	})
	if err != nil {
		return nil, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[Record])
}

// Select returns matching events in the context tenant. Default ordering is by
// occurrence time and ID; QueryConditions controls pagination and other ordering.
func (s *Store) Select(ctx context.Context, filter QueryConditions) ([]*Record, error) {
	return s.selectRecords(ctx, filter, false)
}

// SelectForUpdate locks matching rows until the caller's transaction ends.
// A pool-backed store is rejected because an implicit transaction would release
// the locks before the caller could use them.
func (s *Store) SelectForUpdate(ctx context.Context, filter QueryConditions) ([]*Record, error) {
	if _, ok := s.db.(pgx.Tx); !ok {
		return nil, fmt.Errorf("locking history records requires a transaction")
	}
	return s.selectRecords(ctx, filter, true)
}

func (s *Store) selectRecords(ctx context.Context, filter QueryConditions, lock bool) ([]*Record, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	selectClause, whereClause, orderByClause, limitClause, args := filter.PrepareSQL(tenantUUID)
	statement := selectClause + " FROM node_history " + whereClause + orderByClause + limitClause
	if lock {
		statement += " FOR UPDATE"
	}
	rows, err := s.db.Query(ctx, statement, args)
	if err != nil {
		return nil, fmt.Errorf("failed to execute query: %w", err)
	}
	records, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[Record])
	if err != nil {
		return nil, fmt.Errorf("failed to collect query results: %w", err)
	}
	return records, nil
}

// Query returns a page of matching events and their total count before pagination.
// The count and page use separate statements; their snapshot consistency follows
// the caller's transaction isolation level. Pool-backed stores retain parallel
// count/page reads; transaction-backed stores use their connection sequentially.
func (s *Store) Query(ctx context.Context, filter QueryConditions) (int, []*Record, error) {
	if err := filter.Validate(); err != nil {
		return 0, nil, err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, whereClause, _, _, args := filter.PrepareSQL(tenantUUID)
	var count int
	var records []*Record
	var countErr, selectErr error
	countRecords := func() {
		countErr = s.db.QueryRow(ctx, "SELECT COUNT(id) FROM node_history "+whereClause, args).Scan(&count)
	}
	selectRecords := func() {
		records, selectErr = s.Select(ctx, filter)
	}
	if _, transaction := s.db.(pgx.Tx); transaction {
		countRecords()
		if countErr == nil {
			selectRecords()
		}
	} else {
		var wg sync.WaitGroup
		wg.Go(countRecords)
		wg.Go(selectRecords)
		wg.Wait()
	}
	if countErr != nil {
		return 0, nil, fmt.Errorf("failed to scan query results: %w", countErr)
	}
	if selectErr != nil {
		return 0, nil, selectErr
	}
	return count, records, nil
}
