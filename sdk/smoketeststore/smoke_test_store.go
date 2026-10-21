// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package smoketeststore persists the latest result of every per-module smoke
// test executed against a (tenant, config) pair. It is a thin storage layer:
// it does not know about the smoke-test registry, does not run anything, and
// does not interpret status values. Callers (the smoke-test runner) own all
// of that logic.
package smoketeststore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound is returned by Get when no row exists for the requested
// (tenant_uuid, config_id, workflow_id) tuple.
var ErrNotFound = errors.New("smoke test row not found")

// ErrAttemptSuperseded is returned when a stale attempt tries to overwrite a
// newer dispatch generation.
var ErrAttemptSuperseded = errors.New("smoke test attempt superseded")

// SmokeTestRow mirrors a row in the tenant_module_smoke_tests table.
//
// Nullable columns are exposed as pointers (or json.RawMessage for jsonb) so
// that callers can distinguish "set to empty" from "unset".
type SmokeTestRow struct {
	TenantUUID uuid.UUID
	ConfigID   int64
	// WorkflowID is the smoke-test registry and persistence key (for example,
	// "ssh.connectivity"). The runner derives the Temporal workflow ID from
	// ConfigID, WorkflowID, and Attempt.
	WorkflowID string
	// Attempt identifies the durable dispatch generation used in the Temporal
	// workflow ID. Zero is reserved for rows created before attempt tracking.
	Attempt    int
	ModuleName string
	// Status is one of "pending", "passed", "failed", "skipped". The store
	// does not enforce this; the runner is the source of truth.
	Status      string
	Message     string
	DetailsJSON json.RawMessage
	EvidenceURL *string
	// RunID is the Temporal run id of the latest execution.
	RunID      *string
	InputsJSON json.RawMessage
	RanBy      *string
	// RanAt is set by the caller. If the zero value is passed, the database
	// default (now()) is used on insert and the prior value is preserved on
	// conflict update.
	RanAt time.Time
}

// SmokeTestStore persists per-module smoke-test results keyed by
// (tenant_uuid, config_id, workflow_id).
type SmokeTestStore interface {
	// BeginDispatch atomically creates a pending first attempt, preserves an
	// existing pending attempt, or advances a terminal row to its next attempt.
	// The returned row is the durable source of the Temporal workflow ID.
	BeginDispatch(ctx context.Context, row SmokeTestRow) (SmokeTestRow, error)

	// Upsert inserts a row or updates the matching attempt. A stale attempt
	// returns ErrAttemptSuperseded. Logs are not stored; callers derive the
	// Temporal workflow ID and combine it with RunID when fetching them.
	Upsert(ctx context.Context, row SmokeTestRow) error

	// Get returns the row for the given (tenant_uuid, config_id,
	// workflow_id), or ErrNotFound if no such row exists.
	Get(ctx context.Context, tenantUUID string, configID int64, workflowID string) (SmokeTestRow, error)

	// ListForConfig returns every row for the given (tenant_uuid, config_id),
	// ordered by workflow_id ascending. Rows for other configs of the same
	// tenant are ignored.
	ListForConfig(ctx context.Context, tenantUUID string, configID int64) ([]SmokeTestRow, error)
}
