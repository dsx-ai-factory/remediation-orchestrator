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
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func newTestServerStore(t *testing.T) (*ServerStore, *pgxstore.PGXStore) {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	mainStore, _, err := pgxstore.NewPGXStore(ctx, pool.Config().ConnString(), nil, slog.Default())
	if err != nil {
		t.Fatalf("failed to create main store: %v", err)
	}
	return NewServerStore(pool), mainStore
}

// GetWorkflowRuns must only return rows for the tenant on the request context;
// the dashboard query previously returned all rows globally.
func TestServerStore_GetWorkflowRunsTenantIsolation(t *testing.T) {
	ctx := context.Background()
	ss, mainStore := newTestServerStore(t)

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB.String())

	if err := mainStore.InsertTemporalWorkflowRun(ctxA, "wf-a", "run-a", "test_workflow_type", time.Now().Add(-time.Hour), nil, nil); err != nil {
		t.Fatalf("insert A: %v", err)
	}
	if err := mainStore.InsertTemporalWorkflowRun(ctxB, "wf-b", "run-b", "test_workflow_type", time.Now().Add(-time.Hour), nil, nil); err != nil {
		t.Fatalf("insert B: %v", err)
	}

	resA, err := ss.GetWorkflowRuns(ctxA, WorkflowRunsOptions{})
	if err != nil {
		t.Fatalf("GetWorkflowRuns(A): %v", err)
	}
	if resA.TotalCount != 1 || len(resA.Workflows) != 1 || resA.Workflows[0].WorkflowID != "wf-a" {
		t.Errorf("tenantA: got total=%d workflows=%v, want only wf-a", resA.TotalCount, workflowIDs(resA.Workflows))
	}

	resB, err := ss.GetWorkflowRuns(ctxB, WorkflowRunsOptions{})
	if err != nil {
		t.Fatalf("GetWorkflowRuns(B): %v", err)
	}
	if resB.TotalCount != 1 || len(resB.Workflows) != 1 || resB.Workflows[0].WorkflowID != "wf-b" {
		t.Errorf("tenantB: got total=%d workflows=%v, want only wf-b", resB.TotalCount, workflowIDs(resB.Workflows))
	}
}

func workflowIDs(ws []*TemporalWorkflowRun) []string {
	ids := make([]string, len(ws))
	for i, w := range ws {
		ids[i] = w.WorkflowID
	}
	return ids
}
