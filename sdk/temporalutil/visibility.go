// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"strings"

	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
)

// WorkflowLister lists workflow executions from Temporal visibility.
type WorkflowLister interface {
	ListWorkflow(context.Context, *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
}

const workflowVisibilityPageSize = 100

// EscapeVisibilityValue escapes backslashes as well as quotes because
// Temporal's query parser reads a backslash as an escape character, so a
// backslash before a doubled quote would still end the string early.
func EscapeVisibilityValue(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(s)
}

// ListAllWorkflowExecutions returns every page for a visibility query in order.
// It returns no partial results when listing any page fails.
func ListAllWorkflowExecutions(ctx context.Context, lister WorkflowLister, query string) ([]*workflowpb.WorkflowExecutionInfo, error) {
	executions := make([]*workflowpb.WorkflowExecutionInfo, 0)
	var nextPageToken []byte
	for {
		response, err := lister.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
			Query:         query,
			PageSize:      workflowVisibilityPageSize,
			NextPageToken: nextPageToken,
		})
		if err != nil {
			return nil, err
		}
		executions = append(executions, response.GetExecutions()...)
		if len(response.NextPageToken) == 0 {
			break
		}
		nextPageToken = response.NextPageToken
	}
	return executions, nil
}
