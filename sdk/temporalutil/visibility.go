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
	"strings"

	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
)

// WorkflowLister lists workflow executions from Temporal visibility.
type WorkflowLister interface {
	ListWorkflow(context.Context, *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
}

const workflowVisibilityPageSize = 100

func EscapeVisibilityValue(s string) string {
	return strings.ReplaceAll(s, "'", "''")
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
