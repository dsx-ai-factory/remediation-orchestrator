// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowexec

import (
	"fmt"
	"maps"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// SearchAttributeTenantUUID is the canonical Temporal ownership attribute.
const SearchAttributeTenantUUID = "TenantUUID"

var tenantUUIDSearchAttribute = temporal.NewSearchAttributeKeyKeyword(SearchAttributeTenantUUID)

func startOptions(options client.StartWorkflowOptions, workflowID string, tenantIdentity identity.TenantIdentity) (client.StartWorkflowOptions, error) {
	if options.ID != "" {
		return client.StartWorkflowOptions{}, conflictingIDError("StartWorkflowOptions.ID")
	}
	options.ID = workflowID
	options.Memo = tenantMemo(options.Memo, tenantIdentity)
	options.TypedSearchAttributes = tenantSearchAttributes(options.TypedSearchAttributes, tenantIdentity)
	return options, nil
}

func childOptions(mode Mode, options workflow.ChildWorkflowOptions, workflowID string, tenantIdentity identity.TenantIdentity) (workflow.ChildWorkflowOptions, error) {
	if options.WorkflowID != "" {
		return workflow.ChildWorkflowOptions{}, conflictingIDError("ChildWorkflowOptions.WorkflowID")
	}
	options.WorkflowID = workflowID
	if mode == ModeSingle {
		return options, nil
	}
	options.Memo = tenantMemo(options.Memo, tenantIdentity)
	options.TypedSearchAttributes = tenantSearchAttributes(options.TypedSearchAttributes, tenantIdentity)
	return options, nil
}

func scheduleAction(action client.ScheduleWorkflowAction, workflowID string, tenantIdentity identity.TenantIdentity) (client.ScheduleWorkflowAction, error) {
	if action.ID != "" {
		return client.ScheduleWorkflowAction{}, conflictingIDError("ScheduleWorkflowAction.ID")
	}
	action.ID = workflowID
	action.Memo = tenantMemo(action.Memo, tenantIdentity)
	action.TypedSearchAttributes = tenantSearchAttributes(action.TypedSearchAttributes, tenantIdentity)
	return action, nil
}

func tenantMemo(memo map[string]any, tenantIdentity identity.TenantIdentity) map[string]any {
	result := maps.Clone(memo)
	if result == nil {
		result = make(map[string]any, 2)
	}
	result[tenantcontext.WorkflowMemoKeyTenantUUID] = tenantIdentity.TenantUUID
	result[tenantcontext.WorkflowMemoKeyTenantID] = tenantIdentity.TenantID
	return result
}

func tenantSearchAttributes(searchAttributes temporal.SearchAttributes, tenantIdentity identity.TenantIdentity) temporal.SearchAttributes {
	return temporal.NewSearchAttributes(
		searchAttributes.Copy(),
		tenantUUIDSearchAttribute.ValueSet(tenantIdentity.TenantUUID),
	)
}

func conflictingIDError(field string) error {
	return fmt.Errorf("%s must be empty; use LogicalID or AutoID", field)
}
