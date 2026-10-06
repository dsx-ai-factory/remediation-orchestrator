// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalindexer

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestScriptBackfillBatchActivity(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	ms, _, err := pgxstore.NewPGXStore(ctx, pool.Config().ConnString(), nil, slog.Default())
	if err != nil {
		t.Fatalf("NewPGXStore: %v", err)
	}

	sb := &scriptBackfill{pool: pool}
	now := time.Now().UTC().Truncate(time.Millisecond)

	insertScriptRun := func(workflowID, runID string, startedAt time.Time, skipIndexing bool) {
		t.Helper()
		_, err := ms.InsertWorkflowRun(ctx, workflowID, runID, "test.star", json.RawMessage(`{}`), startedAt, nil, skipIndexing)
		if err != nil {
			t.Fatalf("InsertWorkflowRun %s/%s: %v", workflowID, runID, err)
		}
	}

	countTemporalRuns := func() int {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM temporal_runs WHERE workflow_type = $1`, core.ScriptWorkflowName).Scan(&count); err != nil {
			t.Fatalf("count temporal_runs: %v", err)
		}
		return count
	}

	t.Run("inserts missing rows", func(t *testing.T) {
		insertScriptRun("wf-backfill-1", "run-1", now, false)
		insertScriptRun("wf-backfill-2", "run-2", now, false)

		result, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{})
		if err != nil {
			t.Fatalf("batchActivity: %v", err)
		}
		if result.ProcessedCount != 2 {
			t.Errorf("ProcessedCount: got %d, want 2", result.ProcessedCount)
		}

		// Verify workflow_type is set correctly
		var wfType string
		if err := pool.QueryRow(ctx,
			`SELECT workflow_type FROM temporal_runs WHERE workflow_id = $1 AND run_id = $2`,
			"wf-backfill-1", "run-1",
		).Scan(&wfType); err != nil {
			t.Fatalf("query workflow_type: %v", err)
		}
		if wfType != core.ScriptWorkflowName {
			t.Errorf("workflow_type: got %s, want %s", wfType, core.ScriptWorkflowName)
		}
	})

	t.Run("idempotent", func(t *testing.T) {
		insertScriptRun("wf-idem-1", "run-1", now, false)

		if _, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{}); err != nil {
			t.Fatalf("first run: %v", err)
		}
		before := countTemporalRuns()

		result, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{})
		if err != nil {
			t.Fatalf("second run: %v", err)
		}
		if result.ProcessedCount != 0 {
			t.Errorf("second run ProcessedCount: got %d, want 0", result.ProcessedCount)
		}
		if countTemporalRuns() != before {
			t.Errorf("row count changed on second run")
		}
	})

	t.Run("skips skip_indexing rows", func(t *testing.T) {
		insertScriptRun("wf-skip-1", "run-1", now, true)

		before := countTemporalRuns()
		result, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{})
		if err != nil {
			t.Fatalf("batchActivity: %v", err)
		}
		if result.ProcessedCount != 0 {
			t.Errorf("ProcessedCount: got %d, want 0", result.ProcessedCount)
		}
		if countTemporalRuns() != before {
			t.Errorf("skip_indexing row was unexpectedly inserted")
		}
	})

	t.Run("skips already-present rows", func(t *testing.T) {
		insertScriptRun("wf-present-1", "run-1", now, false)

		// Pre-insert into temporal_runs
		if err := ms.InsertTemporalWorkflowRun(ctx, "wf-present-1", "run-1", core.ScriptWorkflowName, now, nil, nil); err != nil {
			t.Fatalf("pre-insert temporal run: %v", err)
		}

		before := countTemporalRuns()
		result, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{})
		if err != nil {
			t.Fatalf("batchActivity: %v", err)
		}
		if result.ProcessedCount != 0 {
			t.Errorf("ProcessedCount: got %d, want 0 (row already existed)", result.ProcessedCount)
		}
		if countTemporalRuns() != before {
			t.Errorf("duplicate row was inserted")
		}
	})

	t.Run("propagates tenant_uuid from source rows", func(t *testing.T) {
		tenantA := uuid.New()
		ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())

		if _, err := ms.InsertWorkflowRun(ctxA, "wf-tenant-prop", "run-1", "test.star", json.RawMessage(`{}`), now, nil, false); err != nil {
			t.Fatalf("InsertWorkflowRun(tenantA): %v", err)
		}

		if _, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{}); err != nil {
			t.Fatalf("batchActivity: %v", err)
		}

		var got uuid.UUID
		if err := pool.QueryRow(ctx,
			`SELECT tenant_uuid FROM temporal_runs WHERE workflow_id = $1 AND run_id = $2`,
			"wf-tenant-prop", "run-1",
		).Scan(&got); err != nil {
			t.Fatalf("query tenant_uuid: %v", err)
		}
		if got != tenantA {
			t.Errorf("tenant_uuid: got %v, want %v (backfill must carry source row's tenant)", got, tenantA)
		}
	})

	t.Run("date range filter", func(t *testing.T) {
		early := now.Add(-2 * time.Hour)
		late := now.Add(2 * time.Hour)

		insertScriptRun("wf-range-early", "run-1", early, false)
		insertScriptRun("wf-range-late", "run-1", late, false)

		cutoff := now // only backfill runs started after now
		result, err := sb.batchActivity(ctx, ScriptBackfillBatchArgs{StartedAfter: &cutoff})
		if err != nil {
			t.Fatalf("batchActivity: %v", err)
		}
		if result.ProcessedCount != 1 {
			t.Errorf("ProcessedCount: got %d, want 1", result.ProcessedCount)
		}

		// early run must not be in temporal_runs
		var exists bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM temporal_runs WHERE workflow_id = $1 AND run_id = $2)`,
			"wf-range-early", "run-1",
		).Scan(&exists); err != nil {
			t.Fatalf("check early run: %v", err)
		}
		if exists {
			t.Error("early run was backfilled despite StartedAfter filter")
		}
	})
}
