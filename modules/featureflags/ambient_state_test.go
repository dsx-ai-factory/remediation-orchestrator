// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package featureflags

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestGetAmbientState_TenantScopedWorkflowRun(t *testing.T) {
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantA.String())

	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	insertRunningWorkflowWithContext(t, ctxA, s, "wf-tenant-a", "run-a")
	module := newTestModule(t, s)

	queryCalls := 0
	mockTC := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			if workflowID != "wf-tenant-a" {
				t.Fatalf("DescribeWorkflowExecution workflowID = %q, want %q", workflowID, "wf-tenant-a")
			}
			if runID != "" {
				t.Fatalf("DescribeWorkflowExecution runID = %q, want empty", runID)
			}
			return describeWorkflowExecutionResponse(workflowID, "run-a"), nil
		},
		QueryWorkflowFunc: func(_ context.Context, workflowID, runID, queryType string, _ ...interface{}) (converter.EncodedValue, error) {
			queryCalls++
			if workflowID != "wf-tenant-a" {
				t.Fatalf("QueryWorkflow workflowID = %q, want %q", workflowID, "wf-tenant-a")
			}
			if runID != "run-a" {
				t.Fatalf("QueryWorkflow runID = %q, want %q", runID, "run-a")
			}
			if queryType != "all_ambient_flags" {
				t.Fatalf("QueryWorkflow queryType = %q, want %q", queryType, "all_ambient_flags")
			}
			return &fakeEncodedValue{val: map[string]bool{"flag_a": true}}, nil
		},
	}

	result, err := module.GetAmbientState(temporalutil.WithClient(ctxA, mockTC), "wf-tenant-a")
	if err != nil {
		t.Fatalf("GetAmbientState returned error: %v", err)
	}
	if queryCalls != 1 {
		t.Fatalf("QueryWorkflow calls = %d, want 1", queryCalls)
	}
	if result.WorkflowID != "wf-tenant-a" {
		t.Fatalf("WorkflowID = %q, want %q", result.WorkflowID, "wf-tenant-a")
	}
	if result.RunID != "run-a" {
		t.Fatalf("RunID = %q, want %q", result.RunID, "run-a")
	}
	if len(result.Flags) != 1 || result.Flags[0].FlagName != "flag_a" || !result.Flags[0].Enabled {
		t.Fatalf("Flags = %+v, want [{FlagName:flag_a Enabled:true}]", result.Flags)
	}
}

func TestGetAmbientState_DefaultTenantWorkflowRun(t *testing.T) {
	ctxDefault := context.Background()

	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	insertRunningWorkflow(t, s, "wf-default", "run-default")
	module := newTestModule(t, s)

	queryCalls := 0
	mockTC := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			if workflowID != "wf-default" {
				t.Fatalf("DescribeWorkflowExecution workflowID = %q, want %q", workflowID, "wf-default")
			}
			if runID != "" {
				t.Fatalf("DescribeWorkflowExecution runID = %q, want empty", runID)
			}
			return describeWorkflowExecutionResponse(workflowID, "run-default"), nil
		},
		QueryWorkflowFunc: func(_ context.Context, workflowID, runID, queryType string, _ ...interface{}) (converter.EncodedValue, error) {
			queryCalls++
			if workflowID != "wf-default" {
				t.Fatalf("QueryWorkflow workflowID = %q, want %q", workflowID, "wf-default")
			}
			if runID != "run-default" {
				t.Fatalf("QueryWorkflow runID = %q, want %q", runID, "run-default")
			}
			if queryType != "all_ambient_flags" {
				t.Fatalf("QueryWorkflow queryType = %q, want %q", queryType, "all_ambient_flags")
			}
			return &fakeEncodedValue{val: map[string]bool{"default_flag": true}}, nil
		},
	}

	result, err := module.GetAmbientState(temporalutil.WithClient(ctxDefault, mockTC), "wf-default")
	if err != nil {
		t.Fatalf("GetAmbientState returned error: %v", err)
	}
	if queryCalls != 1 {
		t.Fatalf("QueryWorkflow calls = %d, want 1", queryCalls)
	}
	if result.WorkflowID != "wf-default" {
		t.Fatalf("WorkflowID = %q, want %q", result.WorkflowID, "wf-default")
	}
	if result.RunID != "run-default" {
		t.Fatalf("RunID = %q, want %q", result.RunID, "run-default")
	}
	if len(result.Flags) != 1 || result.Flags[0].FlagName != "default_flag" || !result.Flags[0].Enabled {
		t.Fatalf("Flags = %+v, want [{FlagName:default_flag Enabled:true}]", result.Flags)
	}
}

func TestGetAmbientState_HidesOtherTenantWorkflow(t *testing.T) {
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tenantB := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantB.String())

	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	insertRunningWorkflowWithContext(t, ctxA, s, "wf-tenant-a", "run-a")
	module := newTestModule(t, s)

	queryCalled := false
	mockTC := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(_ context.Context, workflowID, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return describeWorkflowExecutionResponse(workflowID, "run-a"), nil
		},
		QueryWorkflowFunc: func(_ context.Context, _, _, _ string, _ ...interface{}) (converter.EncodedValue, error) {
			queryCalled = true
			return &fakeEncodedValue{val: map[string]bool{}}, nil
		},
	}

	_, err := module.GetAmbientState(temporalutil.WithClient(ctxB, mockTC), "wf-tenant-a")
	if !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatalf("GetAmbientState error = %v, want ErrWorkflowNotFound", err)
	}
	if queryCalled {
		t.Fatal("QueryWorkflow was called for a workflow owned by another tenant")
	}
}

func TestGetAmbientState_DefaultTenantHidesNonDefaultTenantWorkflow(t *testing.T) {
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantA.String())
	ctxDefault := context.Background()

	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	insertRunningWorkflowWithContext(t, ctxA, s, "wf-tenant-a", "run-a")
	module := newTestModule(t, s)

	queryCalled := false
	mockTC := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(_ context.Context, workflowID, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return describeWorkflowExecutionResponse(workflowID, "run-a"), nil
		},
		QueryWorkflowFunc: func(_ context.Context, _, _, _ string, _ ...interface{}) (converter.EncodedValue, error) {
			queryCalled = true
			return &fakeEncodedValue{val: map[string]bool{}}, nil
		},
	}

	_, err := module.GetAmbientState(temporalutil.WithClient(ctxDefault, mockTC), "wf-tenant-a")
	if !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatalf("GetAmbientState error = %v, want ErrWorkflowNotFound", err)
	}
	if queryCalled {
		t.Fatal("QueryWorkflow was called for a non-default tenant workflow from default context")
	}
}
