// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptserver

import (
	"context"
	"slices"
	"strconv"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	sdkworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	bulkTenantA      = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	bulkTenantB      = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	bulkRequestRunID = "11111111-1111-1111-1111-111111111111"
	bulkCurrentRunID = "22222222-2222-2222-2222-222222222222"
)

// bulkActivityClient resolves an empty run ID to currentRunID, as Temporal
// resolves it to the current run.
type bulkActivityClient struct {
	client.Client
	ownerUUID    string
	currentRunID string
	status       enums.WorkflowExecutionStatus
	describeErr  error
	omitRunID    bool
	actionErr    error
	actions      []string
}

func (c *bulkActivityClient) DescribeWorkflowExecution(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if c.describeErr != nil {
		return nil, c.describeErr
	}
	if runID == "" {
		runID = c.currentRunID
	}
	if c.omitRunID {
		runID = ""
	}
	status := c.status
	if status == enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED {
		status = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
		Status:    status,
		Execution: &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: runID},
		SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
			core.SearchAttributeTenantUUID: {Data: []byte(strconv.Quote(c.ownerUUID))},
		}},
	}}, nil
}

func (c *bulkActivityClient) CancelWorkflow(_ context.Context, workflowID, runID string) error {
	c.actions = append(c.actions, "cancel "+workflowID+" "+runID)
	return c.actionErr
}

func (c *bulkActivityClient) TerminateWorkflow(_ context.Context, workflowID, runID, _ string, _ ...interface{}) error {
	c.actions = append(c.actions, "terminate "+workflowID+" "+runID)
	return c.actionErr
}

func (c *bulkActivityClient) SignalWorkflow(_ context.Context, workflowID, runID, _ string, _ interface{}) error {
	c.actions = append(c.actions, "signal "+workflowID+" "+runID)
	return c.actionErr
}

type headerFields map[string]*commonpb.Payload

func (h headerFields) Set(key string, value *commonpb.Payload) { h[key] = value }

// executeBulkActivity runs fn as tenant A through the real tenant propagator.
func executeBulkActivity(t *testing.T, fake *bulkActivityClient, fn, args, result any) {
	t.Helper()
	propagator := tenantcontext.NewPropagator()
	header := headerFields{}
	if err := propagator.Inject(tenantcontext.WithTenantUUIDInContext(t.Context(), bulkTenantA), header); err != nil {
		t.Fatal(err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetWorkerOptions(sdkworker.Options{Interceptors: []interceptor.WorkerInterceptor{temporaltest.ActivityClient(fake)}})
	env.SetContextPropagators([]workflow.ContextPropagator{propagator})
	env.SetHeader(&commonpb.Header{Fields: header})
	env.RegisterActivity(fn)
	encoded, err := env.ExecuteActivity(fn, args)
	if err != nil {
		t.Fatal(err)
	}
	if err := encoded.Get(result); err != nil {
		t.Fatal(err)
	}
}

type bulkOutcome struct {
	success, failed int
	errors          []WorkflowError
}

func TestBulkActivitiesActOnCheckedRun(t *testing.T) {
	for _, op := range []struct {
		name, action string
		run          func(*testing.T, *bulkActivityClient, []WorkflowIdentifier) bulkOutcome
	}{
		{"cancel", "cancel", func(t *testing.T, fake *bulkActivityClient, targets []WorkflowIdentifier) bulkOutcome {
			var result BulkCancelActivityResult
			executeBulkActivity(t, fake, NewBulkCancelActivity().Execute, BulkCancelActivityArgs{Workflows: targets}, &result)
			return bulkOutcome{result.SuccessCount, result.FailedCount, result.Errors}
		}},
		{"terminate", "terminate", func(t *testing.T, fake *bulkActivityClient, targets []WorkflowIdentifier) bulkOutcome {
			var result BulkTerminateActivityResult
			executeBulkActivity(t, fake, NewBulkTerminateActivity().Execute, BulkTerminateActivityArgs{Workflows: targets}, &result)
			return bulkOutcome{result.SuccessCount, result.FailedCount, result.Errors}
		}},
		{"restart", "signal", func(t *testing.T, fake *bulkActivityClient, targets []WorkflowIdentifier) bulkOutcome {
			var result BulkRestartActivityResult
			executeBulkActivity(t, fake, NewBulkRestartSignalActivity().Execute, BulkRestartActivityArgs{Workflows: targets}, &result)
			return bulkOutcome{result.SuccessCount, result.FailedCount, result.Errors}
		}},
	} {
		for _, tc := range []struct {
			name        string
			fake        bulkActivityClient
			target      WorkflowIdentifier
			wantRunID   string
			wantFailure string
		}{
			{name: "owner", fake: bulkActivityClient{ownerUUID: bulkTenantA}, target: WorkflowIdentifier{WorkflowID: "target", RunID: bulkRequestRunID}, wantRunID: bulkRequestRunID},
			{name: "owner without run ID", fake: bulkActivityClient{ownerUUID: bulkTenantA}, target: WorkflowIdentifier{WorkflowID: "target"}, wantRunID: bulkCurrentRunID},
			{name: "other tenant", fake: bulkActivityClient{ownerUUID: bulkTenantB}, target: WorkflowIdentifier{WorkflowID: "target", RunID: bulkRequestRunID}, wantFailure: "workflow or run not found"},
			{name: "missing", fake: bulkActivityClient{describeErr: serviceerror.NewNotFound("missing")}, target: WorkflowIdentifier{WorkflowID: "target", RunID: bulkRequestRunID}, wantFailure: "workflow or run not found"},
			{name: "malformed run ID", fake: bulkActivityClient{describeErr: serviceerror.NewInvalidArgument("Invalid RunId.")}, target: WorkflowIdentifier{WorkflowID: "target", RunID: "run-1"}, wantFailure: "workflow or run not found"},
			{name: "describe unavailable", fake: bulkActivityClient{describeErr: serviceerror.NewUnavailable("frontend unavailable")}, target: WorkflowIdentifier{WorkflowID: "target", RunID: bulkRequestRunID}, wantFailure: "Failed to describe workflow"},
			{name: "describe without run ID", fake: bulkActivityClient{ownerUUID: bulkTenantA, omitRunID: true}, target: WorkflowIdentifier{WorkflowID: "target"}, wantFailure: "Failed to describe workflow"},
			{name: "empty workflow ID", fake: bulkActivityClient{ownerUUID: bulkTenantA}, target: WorkflowIdentifier{RunID: bulkRequestRunID}, wantFailure: "Empty workflow ID"},
		} {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				fake := tc.fake
				fake.currentRunID = bulkCurrentRunID
				got := op.run(t, &fake, []WorkflowIdentifier{tc.target})

				var wantActions []string
				want := bulkOutcome{failed: 1}
				if tc.wantFailure == "" {
					wantActions = []string{op.action + " " + tc.target.WorkflowID + " " + tc.wantRunID}
					want = bulkOutcome{success: 1}
				}
				if !slices.Equal(fake.actions, wantActions) || got.success != want.success || got.failed != want.failed {
					t.Fatalf("actions = %q, success = %d, failed = %d; want actions %q, success %d, failed %d", fake.actions, got.success, got.failed, wantActions, want.success, want.failed)
				}
				if tc.wantFailure != "" && (len(got.errors) != 1 || got.errors[0].Error != tc.wantFailure || got.errors[0].RunID != tc.target.RunID) {
					t.Fatalf("errors = %+v, want one %q for run %q", got.errors, tc.wantFailure, tc.target.RunID)
				}
			})
		}
	}
}

func TestBulkRestartReportsClosedRunWithoutRunID(t *testing.T) {
	fake := &bulkActivityClient{
		ownerUUID:    bulkTenantA,
		currentRunID: bulkCurrentRunID,
		status:       enums.WORKFLOW_EXECUTION_STATUS_COMPLETED,
		actionErr:    serviceerror.NewNotFound("workflow execution already completed"),
	}
	var result BulkRestartActivityResult
	executeBulkActivity(t, fake, NewBulkRestartSignalActivity().Execute, BulkRestartActivityArgs{Workflows: []WorkflowIdentifier{{WorkflowID: "target"}}}, &result)
	if result.FailedCount != 1 || len(result.Errors) != 1 || result.Errors[0].Error != "run "+bulkCurrentRunID+" already completed" {
		t.Fatalf("result = %+v", result)
	}
}
