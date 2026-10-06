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
	"fmt"

	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// InsertRunFromTemporal describes a workflow execution and inserts it into
// temporal_runs. Callers only need to supply workflowID and runID; all other
// fields (workflow type, start time, parent) are fetched via DescribeWorkflowExecution.
func InsertRunFromTemporal(ctx context.Context, tc client.Client, s store.Store, workflowID, runID string) error {
	resp, err := tc.DescribeWorkflowExecution(ctx, workflowID, runID)
	if err != nil {
		return fmt.Errorf("describe workflow %s/%s: %w", workflowID, runID, err)
	}
	info := resp.WorkflowExecutionInfo
	if info == nil {
		return fmt.Errorf("describe workflow %s/%s: nil WorkflowExecutionInfo", workflowID, runID)
	}

	workflowType := info.Type.GetName()
	startedAt := info.StartTime.AsTime()

	var parentWorkflowID, parentRunID *string
	if info.ParentExecution != nil {
		parentWorkflowID = &info.ParentExecution.WorkflowId
		parentRunID = &info.ParentExecution.RunId
	}

	return s.InsertTemporalWorkflowRun(ctx, workflowID, runID, workflowType, startedAt, parentWorkflowID, parentRunID)
}
