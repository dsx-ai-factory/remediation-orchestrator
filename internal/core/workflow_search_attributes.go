// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

const (
	SearchAttributeCreatedBy          = "CreatedBy"
	SearchAttributeScriptWorkflowName = "ScriptWorkflowName"
	SearchAttributeHostname           = "Hostname"
	SearchAttributeClusterID          = "ClusterID"
	SearchAttributeTenantUUID         = "TenantUUID"
)

func buildScriptWorkflowSearchAttributes(scriptWorkflowName, hostname, clusterID, createdBy string) temporal.SearchAttributes {
	return temporal.NewSearchAttributes(scriptWorkflowSearchAttributeUpdates(scriptWorkflowName, hostname, clusterID, createdBy)...)
}

func scriptWorkflowSearchAttributeUpdates(scriptWorkflowName, hostname, clusterID, createdBy string) []temporal.SearchAttributeUpdate {
	attrs := []temporal.SearchAttributeUpdate{
		temporal.NewSearchAttributeKeyKeyword(SearchAttributeScriptWorkflowName).ValueSet(scriptWorkflowName),
	}
	if hostname != "" {
		attrs = append(attrs, temporal.NewSearchAttributeKeyKeyword(SearchAttributeHostname).ValueSet(hostname))
	}
	if clusterID != "" {
		attrs = append(attrs, temporal.NewSearchAttributeKeyKeyword(SearchAttributeClusterID).ValueSet(clusterID))
	}
	if createdBy != "" {
		attrs = append(attrs, temporal.NewSearchAttributeKeyKeyword(SearchAttributeCreatedBy).ValueSet(createdBy))
	}
	return attrs
}

func buildWorkflowSearchAttributes(scriptWorkflowName, hostname, clusterID, createdBy, tenantUUID string) temporal.SearchAttributes {
	attrs := scriptWorkflowSearchAttributeUpdates(scriptWorkflowName, hostname, clusterID, createdBy)
	if tenantUUID != "" {
		attrs = append(attrs, temporal.NewSearchAttributeKeyKeyword(SearchAttributeTenantUUID).ValueSet(tenantUUID))
	}
	return temporal.NewSearchAttributes(attrs...)
}

// WorkflowKeywordSearchAttribute normalizes Temporal keyword payload decoding for
// visibility post-filters that cannot trust every workflow to have the same payload encoding.
func WorkflowKeywordSearchAttribute(workflowExecution *workflowpb.WorkflowExecutionInfo, name string) (string, bool) {
	searchAttributes := workflowExecution.GetSearchAttributes()
	if searchAttributes == nil {
		return "", false
	}
	payload, ok := searchAttributes.GetIndexedFields()[name]
	if !ok {
		return "", false
	}

	raw := payload.GetData()
	if len(raw) == 0 {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		if value == "" {
			return "", false
		}
		return value, true
	}

	value = strings.Trim(string(raw), "\"")
	if value == "" {
		return "", false
	}
	return value, true
}

// WorkflowExecutionMatchesTenant treats a missing TenantUUID as default-tenant ownership
// so legacy running workflows remain discoverable after the search attribute rollout.
func WorkflowExecutionMatchesTenant(workflowExecution *workflowpb.WorkflowExecutionInfo, tenantUUID uuid.UUID) bool {
	workflowTenantUUID, ok := WorkflowKeywordSearchAttribute(workflowExecution, SearchAttributeTenantUUID)
	if !ok {
		return tenantUUID == tenant.DefaultTenantUUID
	}
	return workflowTenantUUID == tenantUUID.String()
}

// WorkflowTenantVisibilityQueryClause omits the default-tenant predicate because default
// discovery still needs post-filter access to legacy workflows without TenantUUID.
func WorkflowTenantVisibilityQueryClause(tenantUUID uuid.UUID) string {
	if tenantUUID == tenant.DefaultTenantUUID {
		return ""
	}
	return fmt.Sprintf("%s = %s", SearchAttributeTenantUUID, strconv.Quote(tenantUUID.String()))
}
