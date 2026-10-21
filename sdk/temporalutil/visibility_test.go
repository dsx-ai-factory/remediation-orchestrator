// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"context"
	"errors"
	"testing"

	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
)

type fakeWorkflowLister struct {
	requests  []*workflowservice.ListWorkflowExecutionsRequest
	responses []*workflowservice.ListWorkflowExecutionsResponse
	err       error
}

func (f *fakeWorkflowLister) ListWorkflow(_ context.Context, request *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	f.requests = append(f.requests, request)
	if len(f.requests) > len(f.responses) {
		return nil, f.err
	}
	return f.responses[len(f.requests)-1], nil
}

func TestEscapeVisibilityValue(t *testing.T) {
	testCases := []struct {
		name  string
		value string
		want  string
	}{
		{
			name:  "empty",
			value: "",
			want:  "",
		},
		{
			name:  "no quote",
			value: "break_fix.star",
			want:  "break_fix.star",
		},
		{
			name:  "single quote",
			value: "break'fix.star",
			want:  "break''fix.star",
		},
		{
			name:  "multiple quotes",
			value: "a'b'c",
			want:  "a''b''c",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EscapeVisibilityValue(tc.value); got != tc.want {
				t.Fatalf("EscapeVisibilityValue(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

func TestListAllWorkflowExecutions(t *testing.T) {
	const (
		query        = "ExecutionStatus = 'Running'"
		wantPageSize = 100
	)

	first := &workflowpb.WorkflowExecutionInfo{}
	second := &workflowpb.WorkflowExecutionInfo{}
	lister := &fakeWorkflowLister{responses: []*workflowservice.ListWorkflowExecutionsResponse{
		{Executions: []*workflowpb.WorkflowExecutionInfo{first}, NextPageToken: []byte("page-2")},
		{Executions: []*workflowpb.WorkflowExecutionInfo{second}},
	}}

	executions, err := ListAllWorkflowExecutions(t.Context(), lister, query)
	if err != nil {
		t.Fatalf("ListAllWorkflowExecutions() error = %v", err)
	}
	if len(executions) != 2 || executions[0] != first || executions[1] != second {
		t.Fatalf("executions = %v, want page results in order", executions)
	}
	if len(lister.requests) != 2 {
		t.Fatalf("ListWorkflow call count = %d, want 2", len(lister.requests))
	}
	for _, request := range lister.requests {
		if request.Query != query || request.PageSize != wantPageSize {
			t.Fatalf("request Query/PageSize = %q/%d, want %q/%d", request.Query, request.PageSize, query, wantPageSize)
		}
	}
	if len(lister.requests[0].NextPageToken) != 0 || string(lister.requests[1].NextPageToken) != "page-2" {
		t.Fatalf("page tokens = %q, %q; want empty, page-2", lister.requests[0].NextPageToken, lister.requests[1].NextPageToken)
	}
}

func TestListAllWorkflowExecutionsRejectsPartialResults(t *testing.T) {
	listErr := errors.New("visibility unavailable")
	lister := &fakeWorkflowLister{
		responses: []*workflowservice.ListWorkflowExecutionsResponse{{
			Executions:    []*workflowpb.WorkflowExecutionInfo{{}},
			NextPageToken: []byte("page-2"),
		}},
		err: listErr,
	}

	executions, err := ListAllWorkflowExecutions(t.Context(), lister, "ExecutionStatus = 'Running'")
	if !errors.Is(err, listErr) {
		t.Fatalf("ListAllWorkflowExecutions() error = %v, want %v", err, listErr)
	}
	if executions != nil {
		t.Fatalf("ListAllWorkflowExecutions() executions = %v, want nil", executions)
	}
}
