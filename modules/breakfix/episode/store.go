// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package episode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type database interface {
	Begin(context.Context) (pgx.Tx, error)
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type postgresOperator interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Store preserves repair episode behavior over the shared node-event store.
// It neither enables workflows nor changes ingestion decisions.
type Store struct {
	db       database
	onInsert func(context.Context, *historysdk.Record)
}

// NewStore accepts a pool or transaction. onInsert is an optional observer of
// write attempts, including failed attempts, so adapters can retain their metrics.
// It must not perform required business bookkeeping. The caller owns any
// supplied transaction's commit and rollback.
func NewStore(db database, onInsert func(context.Context, *historysdk.Record)) *Store {
	return &Store{db: db, onInsert: onInsert}
}

// InsertLegacy allocates an episode for entry events and infers association for
// other events, preserving existing history semantics. Callers must route
// presence and other unassociated events to sdk/history instead.
// This method does not enforce one active repair per asset or deduplicate retries.
func (s *Store) InsertLegacy(ctx context.Context, rec *historysdk.Record) error {
	if rec == nil {
		return fmt.Errorf("history record is required")
	}
	return s.insert(ctx, s.db, rec, nil)
}

// BatchInsert preserves legacy episode association for an atomic group of events.
func (s *Store) BatchInsert(ctx context.Context, records []*historysdk.Record) (err error) {
	if len(records) == 0 {
		return nil
	}
	for i, record := range records {
		if record == nil {
			return fmt.Errorf("history record at index %d is required", i)
		}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	for _, rec := range records {
		err = s.insert(ctx, tx, rec, nil)
		if err != nil {
			return fmt.Errorf("failed to insert history for node %s: %w", rec.Hostname, err)
		}
	}
	err = tx.Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// DeleteBreakfix removes a tenant's episode events without enforcing lifecycle integrity.
func (s *Store) DeleteBreakfix(ctx context.Context, breakfixID int) (err error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = s.db.Exec(ctx, "DELETE FROM node_history WHERE breakfix_id=@breakfix_id AND tenant_uuid=@tenant_uuid", pgx.NamedArgs{
		"breakfix_id": breakfixID, "tenant_uuid": tenantUUID,
	})
	return err
}

// SetBreakfixID preserves the existing low-level event reassociation operation.
func (s *Store) SetBreakfixID(ctx context.Context, id int, breakfixID int) (err error) {
	if breakfixID < 0 {
		return errors.New("expecting non-negative breakfix ID")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = s.db.Exec(ctx, `UPDATE node_history SET breakfix_id=@breakfix_id WHERE id=@id AND tenant_uuid=@tenant_uuid`, pgx.NamedArgs{
		"breakfix_id": breakfixID, "id": id, "tenant_uuid": tenantUUID,
	})
	return err
}

func (s *Store) insert(ctx context.Context, pg postgresOperator, rec *historysdk.Record, breakfixID *int) (err error) {
	tags := rec.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	occurredAt := sql.NullTime{Time: rec.OccurredAt, Valid: !rec.OccurredAt.IsZero()}
	createdAt := sql.NullTime{Time: rec.CreatedAt, Valid: !rec.CreatedAt.IsZero()}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	if s.onInsert != nil {
		s.onInsert(ctx, rec)
	}

	switch rec.EventType {
	case ENTERED_BREAKFIX:
		// break_fix ID should be a new number - use sequence to prevent race conditions
		_, err = pg.Exec(ctx,
			`INSERT INTO node_history (hostname, workflow_id, run_id, event_type, tags, created_at, occurred_at, breakfix_id, cluster_id, tenant_uuid)
			VALUES (@hostname, @workflow_id, @run_id, @event_type, @tags,
				COALESCE(@created_at, now()),
				COALESCE(@occurred_at, now()),
				NEXTVAL('breakfix_id_seq'),
				@cluster_id,
				@tenant_uuid
			)`,
			pgx.NamedArgs{
				"hostname": rec.Hostname, "workflow_id": rec.WorkflowID, "run_id": rec.RunID,
				"event_type": rec.EventType, "tags": tags, "created_at": createdAt,
				"occurred_at": occurredAt, "cluster_id": rec.ClusterID, "tenant_uuid": tenantUUID,
			})

	default:
		_, err = pg.Exec(ctx,
			`INSERT INTO node_history (hostname, workflow_id, run_id, event_type, tags, created_at, occurred_at, breakfix_id, cluster_id, tenant_uuid)
			VALUES (@hostname, @workflow_id, @run_id, @event_type, @tags,
				COALESCE(@created_at, now()),
				COALESCE(@occurred_at, now()),
				COALESCE(
					@breakfix_id,
					(SELECT breakfix_id FROM node_history
					 WHERE hostname=@hostname AND tenant_uuid=@tenant_uuid AND event_type=@entered_breakfix
					   AND occurred_at<=COALESCE(@occurred_at, now())
					   AND cluster_id=@cluster_id
					 ORDER BY occurred_at DESC, breakfix_id DESC
					 LIMIT 1),
					NEXTVAL('breakfix_id_seq')
				),
				@cluster_id,
				@tenant_uuid
			)`,
			pgx.NamedArgs{
				"breakfix_id":      breakfixID,
				"hostname":         rec.Hostname,
				"workflow_id":      rec.WorkflowID,
				"run_id":           rec.RunID,
				"event_type":       rec.EventType,
				"tags":             tags,
				"created_at":       createdAt,
				"occurred_at":      occurredAt,
				"cluster_id":       rec.ClusterID,
				"tenant_uuid":      tenantUUID,
				"entered_breakfix": ENTERED_BREAKFIX,
			})
	}
	return err
}

func (s *Store) query(ctx context.Context, pg postgresOperator, filter historysdk.QueryConditions, lock bool) ([]*historysdk.Record, error) {
	store := historysdk.NewStore(pg)
	if lock {
		return store.SelectForUpdate(ctx, filter)
	}
	return store.Select(ctx, filter)
}
