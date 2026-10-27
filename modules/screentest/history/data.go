// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// EventType represents the type of screentest event
type EventType string

// Valid reports whether t is an event type history stores; reads return only
// these. (Starlark writes accept a narrower set — see validateEventType)
func (t EventType) Valid() bool {
	switch t {
	case EventTypeRunning, EventTypePassed, EventTypeFailed, EventTypeUnknown, EventTypeSkipped, EventTypeCanceled:
		return true
	}
	return false
}

const (
	EventTypeRunning  EventType = "RUNNING"
	EventTypePassed   EventType = "PASSED"
	EventTypeFailed   EventType = "FAILED"
	EventTypeUnknown  EventType = "UNKNOWN"
	EventTypeSkipped  EventType = "SKIPPED"
	EventTypeCanceled EventType = "CANCELED"
)

// IsValidEventType reports whether v names one of the six event types. Callers
// taking an event type from outside Go -- a Starlark argument, a query string --
// validate with this rather than passing the value through to SQL, where an
// unrecognised name is indistinguishable from a type that simply has no rows.
func IsValidEventType(v string) bool {
	switch EventType(v) {
	case EventTypeRunning, EventTypePassed, EventTypeFailed,
		EventTypeUnknown, EventTypeSkipped, EventTypeCanceled:
		return true
	default:
		return false
	}
}

// EntityType represents the type of entity in the screentest hierarchy
type EntityType string

const (
	EntityTypeOrchestration EntityType = "orchestration"
	EntityTypePhase         EntityType = "phase"
	EntityTypeGroup         EntityType = "group"
)

// ScreenTestHistory represents a screentest history record
type ScreenTestHistory struct {
	ID               int64             `db:"id" json:"id"`
	CreatedAt        time.Time         `db:"created_at" json:"created_at"`
	OccurredAt       time.Time         `db:"occurred_at" json:"occurred_at"`
	OrchestrationID  int64             `db:"orchestration_id" json:"orchestration_id"`
	PhaseNumber      *int              `db:"phase_number" json:"phase_number,omitempty"`
	PhaseName        *string           `db:"phase_name" json:"phase_name,omitempty"`
	GroupID          *string           `db:"group_id" json:"group_id,omitempty"`
	Hostname         *string           `db:"hostname" json:"hostname,omitempty"`
	DatacenterNodeID *string           `db:"datacenter_node_id" json:"datacenter_node_id,omitempty"`
	EntityType       EntityType        `db:"entity_type" json:"entity_type"`
	TestKind         string            `db:"test_kind" json:"test_kind"`
	EventType        EventType         `db:"event_type" json:"event_type"`
	WorkflowID       string            `db:"workflow_id" json:"workflow_id"`
	RunID            string            `db:"run_id" json:"run_id"`
	Tags             map[string]string `db:"tags" json:"tags"`
}

// determineEntityType returns the entity type based on which fields are populated
func determineEntityType(phaseNumber *int, groupID *string) (EntityType, error) {
	// Check all valid combinations
	if phaseNumber == nil && groupID == nil {
		// Orchestration level: no phase, no group
		return EntityTypeOrchestration, nil
	} else if phaseNumber != nil && groupID == nil {
		// Phase level: has phase, no group
		return EntityTypePhase, nil
	} else if phaseNumber != nil && groupID != nil {
		// Group level: has both phase and group
		return EntityTypeGroup, nil
	} else {
		// Invalid: has group but no phase
		return "", fmt.Errorf("invalid entity fields: group_id is set but phase_number is not")
	}
}

// pgConn is an interface that can be satisfied by *pgx.Conn, *pgxpool.Pool or pgx.Tx
type pgConn interface {
	Exec(ctx context.Context, sql string, arguments ...interface{}) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, optionsAndArgs ...interface{}) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, optionsAndArgs ...interface{}) pgx.Row
}

// Insert inserts a screentest history record
func Insert(ctx context.Context, db pgConn, record *ScreenTestHistory) error {
	entityType, err := determineEntityType(record.PhaseNumber, record.GroupID)
	if err != nil {
		return fmt.Errorf("failed to determine entity type: %w", err)
	}
	record.EntityType = entityType

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	query := `
		INSERT INTO screentest_history (
			tenant_uuid, occurred_at, orchestration_id, phase_number, phase_name, group_id,
			hostname, datacenter_node_id, entity_type, test_kind, event_type,
			workflow_id, run_id, tags
		) VALUES (
			@tenant_uuid, @occurred_at, @orchestration_id, @phase_number, @phase_name, @group_id,
			@hostname, @datacenter_node_id, @entity_type, @test_kind, @event_type,
			@workflow_id, @run_id, @tags
		)
		RETURNING id, created_at`

	args := pgx.NamedArgs{
		"tenant_uuid":        tenantUUID,
		"occurred_at":        record.OccurredAt,
		"orchestration_id":   record.OrchestrationID,
		"phase_number":       record.PhaseNumber,
		"phase_name":         record.PhaseName,
		"group_id":           record.GroupID,
		"hostname":           record.Hostname,
		"datacenter_node_id": record.DatacenterNodeID,
		"entity_type":        record.EntityType,
		"test_kind":          record.TestKind,
		"event_type":         record.EventType,
		"workflow_id":        record.WorkflowID,
		"run_id":             record.RunID,
		"tags":               record.Tags,
	}

	err = db.QueryRow(ctx, query, args).Scan(&record.ID, &record.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to insert screentest history: %w", err)
	}

	return nil
}

// BatchInsert inserts multiple screentest history records in a transaction.
func BatchInsert(ctx context.Context, db pgConn, records []*ScreenTestHistory) error {
	if len(records) == 0 {
		return nil
	}

	// Validate all records first
	for i, record := range records {
		entityType, err := determineEntityType(record.PhaseNumber, record.GroupID)
		if err != nil {
			return fmt.Errorf("invalid entity fields for record %d: %w", i, err)
		}
		record.EntityType = entityType
	}

	// Use a transaction to insert all records
	if tx, ok := db.(pgx.Tx); ok {
		for _, rec := range records {
			if err := Insert(ctx, tx, rec); err != nil {
				return fmt.Errorf("failed to insert history record: %w", err)
			}
		}
		return nil
	}

	// Otherwise, we need a pool to create a transaction
	// This is a limitation - we can't create a transaction from a generic interface
	return fmt.Errorf("batch insert requires a transaction or pool")
}
