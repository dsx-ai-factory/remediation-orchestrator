// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptserver

import (
	"context"
	"errors"

	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/sdk/activity"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
)

// describeBulkTarget checks that a bulk target belongs to the activity's
// tenant. Callers must act on the returned run ID, because an empty request
// run ID can resolve to a different run on the next call.
func describeBulkTarget(ctx context.Context, wf WorkflowIdentifier) (*workflowpb.WorkflowExecutionInfo, *WorkflowError) {
	failure := func(message string) *WorkflowError {
		return &WorkflowError{WorkflowID: wf.WorkflowID, RunID: wf.RunID, Error: message}
	}
	if wf.WorkflowID == "" {
		return nil, failure("Empty workflow ID")
	}
	info, err := core.DescribeWorkflowForTenant(ctx, activity.GetClient(ctx), wf.WorkflowID, wf.RunID)
	if errors.Is(err, core.ErrWorkflowNotInTenant) || core.IsUnresolvedWorkflowTarget(err) {
		return nil, failure("workflow or run not found")
	}
	if err != nil || info.GetExecution().GetRunId() == "" {
		return nil, failure("Failed to describe workflow")
	}
	return info, nil
}
