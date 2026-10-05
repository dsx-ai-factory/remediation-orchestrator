// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil_test

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

// mockDescribeClient embeds client.Client so only DescribeWorkflowExecution needs implementing.
type mockDescribeClient struct {
	client.Client
	resp *workflowservice.DescribeWorkflowExecutionResponse
	err  error
}

func (m *mockDescribeClient) DescribeWorkflowExecution(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	return m.resp, m.err
}

func TestInsertRunFromTemporal(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	ms, _, err := pgxstore.NewPGXStore(ctx, pool.Config().ConnString(), nil, slog.Default())
	if err != nil {
		t.Fatalf("NewPGXStore: %v", err)
	}

	t.Run("no parent", func(t *testing.T) {
		mc := &mockDescribeClient{resp: &workflowservice.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{
				Type:      &commonpb.WorkflowType{Name: "screen-test-orchestration"},
				StartTime: timestamppb.New(now),
			},
		}}

		if err := temporalutil.InsertRunFromTemporal(ctx, mc, ms, "wf-1", "run-1"); err != nil {
			t.Fatalf("InsertRunFromTemporal: %v", err)
		}

		var workflowType string
		err := pool.QueryRow(ctx,
			`SELECT workflow_type FROM temporal_runs WHERE workflow_id = $1 AND run_id = $2`,
			"wf-1", "run-1",
		).Scan(&workflowType)
		if err != nil {
			t.Fatalf("query temporal_runs: %v", err)
		}
		if workflowType != "screen-test-orchestration" {
			t.Errorf("workflow_type: got %s, want screen-test-orchestration", workflowType)
		}
	})

	t.Run("with parent", func(t *testing.T) {
		mc := &mockDescribeClient{resp: &workflowservice.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{
				Type:      &commonpb.WorkflowType{Name: "screen-test-phase"},
				StartTime: timestamppb.New(now),
				ParentExecution: &commonpb.WorkflowExecution{
					WorkflowId: "wf-parent",
					RunId:      "run-parent",
				},
			},
		}}

		if err := temporalutil.InsertRunFromTemporal(ctx, mc, ms, "wf-child", "run-child"); err != nil {
			t.Fatalf("InsertRunFromTemporal: %v", err)
		}

		var parentWfID, parentRunID *string
		err := pool.QueryRow(ctx,
			`SELECT parent_workflow_id, parent_run_id FROM temporal_runs WHERE workflow_id = $1 AND run_id = $2`,
			"wf-child", "run-child",
		).Scan(&parentWfID, &parentRunID)
		if err != nil {
			t.Fatalf("query parent fields: %v", err)
		}
		if parentWfID == nil || *parentWfID != "wf-parent" {
			t.Errorf("parent_workflow_id: got %v, want wf-parent", parentWfID)
		}
		if parentRunID == nil || *parentRunID != "run-parent" {
			t.Errorf("parent_run_id: got %v, want run-parent", parentRunID)
		}
	})

	t.Run("describe error", func(t *testing.T) {
		mc := &mockDescribeClient{err: fmt.Errorf("temporal unavailable")}
		if err := temporalutil.InsertRunFromTemporal(ctx, mc, ms, "wf-err", "run-err"); err == nil {
			t.Fatal("expected error from describe failure")
		}
	})

	t.Run("nil info", func(t *testing.T) {
		mc := &mockDescribeClient{resp: &workflowservice.DescribeWorkflowExecutionResponse{}}
		if err := temporalutil.InsertRunFromTemporal(ctx, mc, ms, "wf-nil", "run-nil"); err == nil {
			t.Fatal("expected error for nil WorkflowExecutionInfo")
		}
	})
}
