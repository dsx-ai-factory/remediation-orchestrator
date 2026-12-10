// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptserver

import (
	"context"
	"strconv"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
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

type bulkActivityClient struct {
	client.Client
	ownerUUID string
	actions   int
}

func (c *bulkActivityClient) DescribeWorkflowExecution(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
		Status:    enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
		Execution: &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: runID},
		SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
			core.SearchAttributeTenantUUID: {Data: []byte(strconv.Quote(c.ownerUUID))},
		}},
	}}, nil
}

func (c *bulkActivityClient) CancelWorkflow(context.Context, string, string) error {
	c.actions++
	return nil
}

func (c *bulkActivityClient) TerminateWorkflow(context.Context, string, string, string, ...interface{}) error {
	c.actions++
	return nil
}

func (c *bulkActivityClient) SignalWorkflow(context.Context, string, string, string, interface{}) error {
	c.actions++
	return nil
}

type headerFields map[string]*commonpb.Payload

func (h headerFields) Set(key string, value *commonpb.Payload) { h[key] = value }

func TestBulkActivitiesCheckTargetTenant(t *testing.T) {
	const tenantA = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	targets := []WorkflowIdentifier{{WorkflowID: "target", RunID: "run-1"}}
	for _, op := range []struct {
		name string
		fn   any
		args any
	}{
		{"cancel", NewBulkCancelActivity().Execute, BulkCancelActivityArgs{Workflows: targets}},
		{"terminate", NewBulkTerminateActivity().Execute, BulkTerminateActivityArgs{Workflows: targets}},
		{"restart", NewBulkRestartSignalActivity().Execute, BulkRestartActivityArgs{Workflows: targets}},
	} {
		for _, owner := range []struct {
			name, uuid  string
			wantActions int
		}{
			{"owner", tenantA, 1},
			{"other tenant", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", 0},
		} {
			t.Run(op.name+"/"+owner.name, func(t *testing.T) {
				fake := &bulkActivityClient{ownerUUID: owner.uuid}
				propagator := tenantcontext.NewPropagator()
				header := headerFields{}
				if err := propagator.Inject(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA), header); err != nil {
					t.Fatal(err)
				}
				var suite testsuite.WorkflowTestSuite
				env := suite.NewTestActivityEnvironment()
				env.SetWorkerOptions(sdkworker.Options{Interceptors: []interceptor.WorkerInterceptor{temporaltest.ActivityClient(fake)}})
				env.SetContextPropagators([]workflow.ContextPropagator{propagator})
				env.SetHeader(&commonpb.Header{Fields: header})
				env.RegisterActivity(op.fn)

				encoded, err := env.ExecuteActivity(op.fn, op.args)
				if err != nil {
					t.Fatal(err)
				}
				var result BulkCancelActivityResult
				if err := encoded.Get(&result); err != nil {
					t.Fatal(err)
				}
				if fake.actions != owner.wantActions || result.SuccessCount != owner.wantActions {
					t.Fatalf("actions = %d, result = %+v", fake.actions, result)
				}
				if owner.wantActions == 0 && (len(result.Errors) != 1 || result.Errors[0].Error != "workflow or run not found") {
					t.Fatalf("cross-tenant target errors = %+v", result.Errors)
				}
			})
		}
	}
}
