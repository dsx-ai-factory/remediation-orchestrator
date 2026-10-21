// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package indexer

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// IndexerStore is the read/update interface used by the Indexer batch loop.
// Both *ScriptStore (script_workflow_runs) and *TemporalStore (temporal_runs) implement it.
// Row insertion is handled externally.
type IndexerStore interface {
	GetRunsToIndex(ctx context.Context, limit int, runningCooldownCutoff time.Time) ([]*IndexerRun, error)
	CountPendingIndexing(ctx context.Context, runningCooldownCutoff time.Time) (int64, error)
	GetIndexerRun(ctx context.Context, workflowID, runID string) (*IndexerRun, error)
	UpdateRun(ctx context.Context, workflowID, runID string, update *IndexerRunUpdate) error
}

// RetentionStore is used by the retention cleanup activity.
type RetentionStore interface {
	DeleteSkippedWorkflowRunsBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, bool, error)
	DeleteOldEventsBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, bool, error)
}

// IndexerRun is the generic run record the Indexer batch loop operates on.
type IndexerRun struct {
	ID               int64
	TenantUUID       *uuid.UUID
	WorkflowID       string
	RunID            string
	WorkflowType     string
	Status           string
	StartedAt        time.Time
	CompletedAt      *time.Time
	CreatedBy        *string
	LastAnalyzedAt   *time.Time
	IndexedByVersion int
	IndexingError    *string
	IndexingRetries  int
	SkipIndexing     bool
	// MetricAttrs are store-specific OTel attributes added to all metric recordings for this run.
	MetricAttrs []attribute.KeyValue
}

// IndexerRunUpdate contains the fields written back to the store after indexing.
type IndexerRunUpdate struct {
	Status           string
	CompletedAt      *time.Time
	CreatedBy        *string
	LastAnalyzedAt   *time.Time
	IndexedByVersion int
	IndexingError    *string
	IndexingRetries  int
}
