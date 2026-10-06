// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package signalstore

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type Signal struct {
	ID               uuid.UUID      `json:"id,omitempty"`
	TenantUUID       uuid.UUID      `json:"tenant_uuid,omitempty"`
	Kind             string         `json:"kind,omitempty"`
	WorkflowID       string         `json:"workflow_id,omitempty"`
	RunID            string         `json:"run_id,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
	CreatedAt        time.Time      `json:"created_at,omitempty"`
	FirstAttemptedAt *time.Time     `json:"first_attempted_at,omitempty"`
	Attempts         int            `json:"attempts,omitempty"`
}

type Client interface {
	Count(ctx context.Context, opts ...GetOption) (int, error)
	Create(ctx context.Context, kind, workflowID, runID string, metadata map[string]any) (string, error)
	Get(ctx context.Context, opts ...GetOption) ([]Signal, error)
	Kinds(ctx context.Context, opts ...GetOption) ([]string, error)
	Remove(ctx context.Context, name string) error
	Mark(ctx context.Context, name string) error
	Reset(ctx context.Context, name string) error
}

type PGClient struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *PGClient {
	return &PGClient{
		pool: pool,
	}
}

func (c *PGClient) Count(ctx context.Context, opts ...GetOption) (int, error) {
	o := newGetOptions(ctx, opts...)

	var sb strings.Builder
	sb.WriteString("SELECT COUNT(*) FROM workflow_signals")
	where, args := o.where()
	sb.WriteString(where)

	var totalCount int
	if err := c.pool.QueryRow(ctx, sb.String(), args).Scan(&totalCount); err != nil {
		return 0, fmt.Errorf("failed to get total signal count: %w", err)
	}
	return totalCount, nil
}

func (c *PGClient) Get(ctx context.Context, opts ...GetOption) ([]Signal, error) {
	o := newGetOptions(ctx, opts...)

	var sb strings.Builder
	sb.WriteString("SELECT tenant_uuid, id, kind, workflow_id, run_id, metadata, created_at, first_attempted_at, attempts FROM workflow_signals")
	where, args := o.where()
	sb.WriteString(where)
	sb.WriteString(" ORDER BY created_at, id")
	paging, pagingArgs := o.pages()
	sb.WriteString(paging)
	if args != nil && pagingArgs != nil {
		maps.Copy(args, pagingArgs)
	}

	rows, err := c.pool.Query(ctx, sb.String(), args)
	if err != nil {
		return nil, fmt.Errorf("failed to query for workflow signals: %w", err)
	}
	records, err := pgx.CollectRows(rows, pgx.RowToStructByName[Signal])
	if err != nil {
		return nil, fmt.Errorf("failed to collect workflow signal records from DB: %w", err)
	}
	return records, nil
}

func (c *PGClient) Create(ctx context.Context, kind, workflowID, runID string, metadata map[string]any) (string, error) {
	var id uuid.UUID
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if err := c.pool.QueryRow(
		ctx,
		"INSERT INTO workflow_signals (tenant_uuid, workflow_id, run_id, kind, metadata) VALUES (@tenant_uuid, @workflow_id, @run_id, @kind, @metadata) RETURNING id;",
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"workflow_id": workflowID,
			"run_id":      runID,
			"kind":        kind,
			"metadata":    metadata,
		}).Scan(&id); err != nil {
		return "", err
	}

	return id.String(), nil
}

// CreateNamed creates a signal with a caller-selected UUID. A retry with the
// same tenant and registration data returns the existing UUID so ambiguous
// activity completion cannot duplicate a durable waiter.
func (c *PGClient) CreateNamed(ctx context.Context, name, kind, workflowID, runID string, metadata map[string]any) (string, error) {
	id, err := uuid.Parse(name)
	if err != nil {
		return "", fmt.Errorf("could not convert name to UUID: %w", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	result, err := c.pool.Exec(ctx, `
		INSERT INTO workflow_signals (tenant_uuid, id, workflow_id, run_id, kind, metadata)
		VALUES (@tenant_uuid, @id, @workflow_id, @run_id, @kind, @metadata)
		ON CONFLICT (id) DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          id,
			"workflow_id": workflowID,
			"run_id":      runID,
			"kind":        kind,
			"metadata":    metadata,
		})
	if err != nil {
		return "", err
	}
	if result.RowsAffected() == 1 {
		return id.String(), nil
	}

	var matches bool
	if err := c.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM workflow_signals
			WHERE tenant_uuid = @tenant_uuid
				AND id = @id
				AND workflow_id = @workflow_id
				AND run_id IS NOT DISTINCT FROM @run_id
				AND kind = @kind
				AND metadata IS NOT DISTINCT FROM @metadata
		)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          id,
			"workflow_id": workflowID,
			"run_id":      runID,
			"kind":        kind,
			"metadata":    metadata,
		}).Scan(&matches); err != nil {
		return "", err
	}
	if !matches {
		return "", fmt.Errorf("signal name %q already exists with different registration data", name)
	}
	return id.String(), nil
}

func (c *PGClient) Kinds(ctx context.Context, opts ...GetOption) ([]string, error) {
	o := newGetOptions(ctx, opts...)

	var sb strings.Builder
	sb.WriteString("SELECT DISTINCT(kind) FROM workflow_signals")
	where, args := o.where()
	sb.WriteString(where)

	rows, err := c.pool.Query(ctx, sb.String(), args)
	if err != nil {
		return nil, fmt.Errorf("failed to query for workflow signal kinds: %w", err)
	}
	kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to collect workflow signal records from DB: %w", err)
	}
	return kinds, nil
}

func (c *PGClient) Remove(ctx context.Context, name string) error {
	id, err := uuid.Parse(name)
	if err != nil {
		return fmt.Errorf("could not convert name to UUID: %w", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = c.pool.Exec(ctx, "DELETE FROM workflow_signals WHERE tenant_uuid = @tenant_uuid AND id = @id",
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          id,
		})
	return err
}

// RemoveMany idempotently removes a tenant-scoped set of signal UUIDs in one
// database operation.
func (c *PGClient) RemoveMany(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(names))
	for _, name := range names {
		id, err := uuid.Parse(name)
		if err != nil {
			return fmt.Errorf("could not convert name to UUID: %w", err)
		}
		ids = append(ids, id)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := c.pool.Exec(ctx,
		"DELETE FROM workflow_signals WHERE tenant_uuid = @tenant_uuid AND id = any (@ids)",
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"ids":         ids,
		})
	return err
}

func (c *PGClient) Mark(ctx context.Context, name string) error {
	id, err := uuid.Parse(name)
	if err != nil {
		return fmt.Errorf("could not convert name to UUID: %w", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = c.pool.Exec(ctx, "UPDATE workflow_signals SET attempts = attempts + 1, first_attempted_at = COALESCE(first_attempted_at, now()) WHERE tenant_uuid = @tenant_uuid AND id = @id",
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          id,
		})
	return err
}

func (c *PGClient) Reset(ctx context.Context, name string) error {
	id, err := uuid.Parse(name)
	if err != nil {
		return fmt.Errorf("could not convert name to UUID: %w", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err = c.pool.Exec(ctx, "UPDATE workflow_signals SET attempts = 0, first_attempted_at = NULL WHERE tenant_uuid = @tenant_uuid AND id = @id",
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          id,
		})
	return err
}
