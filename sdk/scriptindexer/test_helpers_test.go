// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptindexer

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func insertTestTenants(t *testing.T, pool *pgxpool.Pool, tenantUUIDs ...uuid.UUID) {
	t.Helper()
	for _, tenantUUID := range tenantUUIDs {
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO tenants (uuid, id, status)
			VALUES ($1, $2, 'active')`,
			tenantUUID,
			"test-"+tenantUUID.String(),
		); err != nil {
			t.Fatalf("insert test tenant %s: %v", tenantUUID, err)
		}
	}
}

// insertTestWorkflowRun is a helper for tests to insert workflow runs with full data
// It properly separates insert (workflow start) from update (analysis) operations
func insertTestWorkflowRun(ctx context.Context, s *ScriptStore, run *store.WorkflowRun) error {
	// Insert with basic workflow start fields
	id, err := s.mainStore.InsertWorkflowRun(
		ctx,
		run.WorkflowID,
		run.RunID,
		run.ScriptName,
		run.ExecutionMetadata,
		run.StartedAt,
		run.PreviousRunID,
		run.SkipIndexing,
	)
	if err != nil {
		return err
	}
	run.ID = id

	exactCtx := tenantcontext.WithTenantUUIDInContext(
		ctx,
		tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String(),
	)

	// Script-specific fields, if any are set
	var analysis *store.WorkflowRunAnalysisUpdate
	if run.ScriptID != nil || run.WorkflowName != nil || run.ScriptSHA256 != "" {
		analysis = &store.WorkflowRunAnalysisUpdate{
			ScriptID:     run.ScriptID,
			ScriptSHA256: run.ScriptSHA256,
			WorkflowName: run.WorkflowName,
		}
	}

	// Update the run if it has script fields or its indexing state differs from the insert defaults
	if analysis != nil || run.Status != "RUNNING" || run.CompletedAt != nil || run.LastAnalyzedAt != nil || run.IndexedByVersion != 0 || run.IndexingError != nil || run.IndexingRetries != 0 || run.CreatedBy != nil || run.HistoryLength != 0 {
		if err := s.UpdateRun(exactCtx, run.WorkflowID, run.RunID, &indexer.IndexerRunUpdate{
			Status:           run.Status,
			CompletedAt:      run.CompletedAt,
			CreatedBy:        run.CreatedBy,
			LastAnalyzedAt:   run.LastAnalyzedAt,
			IndexedByVersion: run.IndexedByVersion,
			IndexingError:    run.IndexingError,
			IndexingRetries:  run.IndexingRetries,
			HistoryLength:    run.HistoryLength,
			Analysis:         analysis,
		}); err != nil {
			return err
		}
	}

	return nil
}
