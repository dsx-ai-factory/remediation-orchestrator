// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	SearchAttributeCreatedBy          = "CreatedBy"
	SearchAttributeScriptWorkflowName = "ScriptWorkflowName"
	SearchAttributeHostname           = "Hostname"
	SearchAttributeClusterID          = "ClusterID"
	SearchAttributeTenantUUID         = "TenantUUID"
)

// WorkflowVisibility checks ownership of Temporal results against a resolved tenant.
type WorkflowVisibility struct {
	tenantUUID    string
	allowUntagged bool
}

// ResolveWorkflowVisibility uses the same tenant selection as dynamic module loading.
func ResolveWorkflowVisibility(ctx context.Context, executor *workflowexec.TenantExecutor) (WorkflowVisibility, error) {
	selected, err := executor.ResolveIdentity(ctx)
	if err != nil {
		return WorkflowVisibility{}, err
	}
	return WorkflowVisibility{tenantUUID: selected.TenantUUID, allowUntagged: executor.AllowsUntaggedExecutions()}, nil
}

// Matches checks individual executions even when Temporal applied a visibility filter.
func (v WorkflowVisibility) Matches(info *workflowpb.WorkflowExecutionInfo) bool {
	owner, ok := WorkflowKeywordSearchAttribute(info, SearchAttributeTenantUUID)
	if !ok {
		return v.allowUntagged
	}
	return owner == v.tenantUUID
}

// Describe retains pending work and cancellation details
// that Temporal returns outside WorkflowExecutionInfo.
func (v WorkflowVisibility) Describe(ctx context.Context, temporalClient client.Client, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	resp, err := temporalClient.DescribeWorkflowExecution(ctx, workflowID, runID)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.WorkflowExecutionInfo == nil {
		return nil, errors.New("workflow execution info is missing")
	}
	if !v.Matches(resp.WorkflowExecutionInfo) {
		return nil, ErrWorkflowNotInTenant
	}
	return resp, nil
}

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
	return legacyWorkflowVisibility(tenantUUID).Matches(workflowExecution)
}

// ErrWorkflowNotInTenant indicates that a Temporal run does not belong to the selected tenant.
var ErrWorkflowNotInTenant = errors.New("workflow not found")

// DescribeWorkflowForTenant resolves a run before its status, data, or control is accessed.
func DescribeWorkflowForTenant(ctx context.Context, temporalClient client.Client, workflowID, runID string) (*workflowpb.WorkflowExecutionInfo, error) {
	selectedTenant := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	resp, err := legacyWorkflowVisibility(selectedTenant).Describe(ctx, temporalClient, workflowID, runID)
	if err != nil {
		return nil, err
	}
	return resp.WorkflowExecutionInfo, nil
}

// IsUnresolvedWorkflowTarget reports a Temporal error that resolved no
// execution, so the target cannot belong to another tenant. Temporal also
// returns InvalidArgument for existing runs, so only its malformed run ID
// message counts. The message is matched on any error type so that an error
// rebuilt from a stored indexing error still classifies.
func IsUnresolvedWorkflowTarget(err error) bool {
	if err == nil {
		return false
	}
	var notFound *serviceerror.NotFound
	if errors.As(err, &notFound) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "invalid runid")
}

// WorkflowTenantVisibilityQueryClause omits the default-tenant predicate because default
// discovery still needs post-filter access to legacy workflows without TenantUUID.
func WorkflowTenantVisibilityQueryClause(tenantUUID uuid.UUID) string {
	if tenantUUID == tenant.DefaultTenantUUID {
		return ""
	}
	return fmt.Sprintf("%s = %s", SearchAttributeTenantUUID, strconv.Quote(tenantUUID.String()))
}

func legacyWorkflowVisibility(id uuid.UUID) WorkflowVisibility {
	return WorkflowVisibility{tenantUUID: id.String(), allowUntagged: id == tenant.DefaultTenantUUID}
}
