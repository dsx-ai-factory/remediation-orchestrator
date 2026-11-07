// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

type reconciliationClient struct {
	client.Client
	status            enumspb.WorkflowExecutionStatus
	err               error
	workflowID, runID string
}

func (c *reconciliationClient) DescribeWorkflowExecution(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	c.workflowID, c.runID = workflowID, runID
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{Status: c.status}}, c.err
}

func TestReconcileStoppedBreakfix(t *testing.T) {
	for _, tt := range []struct {
		name            string
		status          enumspb.WorkflowExecutionStatus
		err             error
		closed, wantErr bool
	}{
		{name: "terminated", status: enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED, closed: true},
		{name: "canceled", status: enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED, closed: true},
		{name: "running", status: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING},
		{name: "completed", status: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		{name: "failed", status: enumspb.WORKFLOW_EXECUTION_STATUS_FAILED},
		{name: "expired", err: serviceerror.NewNotFound("expired")},
		{name: "unavailable", err: errors.New("unavailable"), wantErr: true},
	} {
		testCase := tt
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			mod, err := NewModuleForTest(t)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			runID := uuid.NewString()
			if insertErr := mod.Insert(ctx, &NodeHistory{Hostname: "node", WorkflowID: "repair", RunID: runID, EventType: ENTERED_BREAKFIX}); insertErr != nil {
				t.Fatal(insertErr)
			}
			tc := &reconciliationClient{status: testCase.status, err: testCase.err}
			ctx = temporalutil.WithClient(ctx, tc)
			for range 2 {
				_, err = mod.reconcileStoppedBreakfix(ctx, struct{}{})
				if (err != nil) != testCase.wantErr {
					t.Fatalf("reconcile error = %v", err)
				}
			}
			if tc.workflowID != "repair" || tc.runID != runID {
				t.Fatalf("described %s/%s", tc.workflowID, tc.runID)
			}
			_, events, err := mod.Query(ctx, QueryConditions{Hostname: "node"})
			if err != nil {
				t.Fatal(err)
			}
			exits := 0
			for _, event := range events {
				if event.EventType == EXITED_BREAKFIX {
					exits++
				}
			}
			want := 0
			if testCase.closed {
				want = 1
			}
			if exits != want {
				t.Fatalf("exit count = %d, want %d", exits, want)
			}
		})
	}
}

func TestReconciliationSchedule(t *testing.T) {
	mod := newModuleWithoutDB(t)
	specs := mod.ScheduleSpecs("queue")
	if len(specs) != 1 || len(specs[0].Spec.Intervals) != 1 {
		t.Fatalf("schedules = %v", specs)
	}
	action, ok := specs[0].Action.(*client.ScheduleWorkflowAction)
	if !ok || action.TaskQueue != "queue" || action.Workflow != reconcileWorkflowName {
		t.Fatalf("action = %v", specs[0].Action)
	}
	if _, err := mod.reconcileStoppedBreakfix(t.Context(), struct{}{}); err == nil {
		t.Fatal("missing client accepted")
	}
}

func TestCloseStoppedBreakfixKeepsEpisodeIdentity(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if insertErr := mod.Insert(ctx, &NodeHistory{Hostname: "node", WorkflowID: "repair", RunID: uuid.NewString(), EventType: ENTERED_BREAKFIX}); insertErr != nil {
		t.Fatal(insertErr)
	}
	_, entries, err := mod.Query(ctx, QueryConditions{Hostname: "node"})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, error = %v", entries, err)
	}
	entered := entries[0]
	if insertErr := mod.Insert(ctx, &NodeHistory{Hostname: "node", WorkflowID: "repair", RunID: uuid.NewString(), EventType: ENTERED_BREAKFIX}); insertErr != nil {
		t.Fatal(insertErr)
	}
	for range 2 {
		if closeErr := mod.closeStoppedBreakfix(ctx, entered, "Terminated"); closeErr != nil {
			t.Fatal(closeErr)
		}
	}
	_, entries, err = mod.Query(ctx, QueryConditions{EventTypes: []string{EXITED_BREAKFIX}})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].BreakfixID != entered.BreakfixID || entries[0].RunID != entered.RunID {
		t.Fatalf("exit attached to wrong episode: %v", entries)
	}
}
