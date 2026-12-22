// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// WorkflowExecution omits raw payloads because activity results enter workflow history.
type WorkflowExecution struct {
	WorkflowID, RunID, FirstRunID            string
	WorkflowType, ScriptWorkflowName, Status string
	ParentWorkflowID, ParentRunID            string
	RootWorkflowID, RootRunID                string
	StartTime, ExecutionTime, CloseTime      *time.Time
}

type WorkflowDescription struct {
	WorkflowExecution
	CancelRequested                         *bool
	HistoryLength, HistorySizeBytes         int64
	PendingActivityCount, PendingChildCount int
	PendingWorkflowTask                     bool
}

type describeWorkflowArgs struct{ WorkflowID, RunID string }

type listWorkflowsArgs struct {
	ScriptWorkflowName, Status                             string
	StartedAfter, StartedBefore, ClosedAfter, ClosedBefore string
	ClusterID, Hostname                                    string
	PageSize                                               int
	PageToken                                              string
}

type workflowPage struct {
	Executions    []*WorkflowExecution
	NextPageToken string
}

func (e *WorkflowExecution) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"workflow_id":          scriptrt.MakeStarValue("Temporal workflow ID.", e.WorkflowID),
		"run_id":               scriptrt.MakeStarValue("Exact run ID.", e.RunID),
		"first_run_id":         scriptrt.MakeStarValue("First run in the execution chain, if available.", e.FirstRunID),
		"workflow_type":        scriptrt.MakeStarValue("Temporal workflow type.", e.WorkflowType),
		"script_workflow_name": scriptrt.MakeStarValue("Script name and entrypoint, if indexed.", e.ScriptWorkflowName),
		"status":               scriptrt.MakeStarValue("Temporal status, such as Running or Canceled.", e.Status),
		"parent_workflow_id":   scriptrt.MakeStarValue("Parent workflow ID, if present.", e.ParentWorkflowID),
		"parent_run_id":        scriptrt.MakeStarValue("Parent run ID, if present.", e.ParentRunID),
		"root_workflow_id":     scriptrt.MakeStarValue("Root workflow ID, if present.", e.RootWorkflowID),
		"root_run_id":          scriptrt.MakeStarValue("Root run ID, if present.", e.RootRunID),
		"start_time":           scriptrt.MakeStarValue("Start time, or None if unavailable.", e.StartTime),
		"execution_time":       scriptrt.MakeStarValue("Scheduled execution time, or None if unavailable.", e.ExecutionTime),
		"close_time":           scriptrt.MakeStarValue("Close time, or None if unavailable.", e.CloseTime),
	}
}

func (d *WorkflowDescription) Attrs() scriptrt.StarDict {
	attrs := d.WorkflowExecution.Attrs()
	attrs["cancel_requested"] = scriptrt.MakeStarValue("Whether cancellation was requested, or None if Temporal omitted extended information.", d.CancelRequested)
	attrs["history_length"] = scriptrt.MakeStarValue("History event count.", d.HistoryLength)
	attrs["history_size_bytes"] = scriptrt.MakeStarValue("Size of workflow history in bytes.", d.HistorySizeBytes)
	attrs["pending_activity_count"] = scriptrt.MakeStarValue("Pending activity count.", d.PendingActivityCount)
	attrs["pending_child_count"] = scriptrt.MakeStarValue("Pending child workflow count.", d.PendingChildCount)
	attrs["pending_workflow_task"] = scriptrt.MakeStarValue("Whether a workflow task is pending.", d.PendingWorkflowTask)
	return attrs
}

func (tm *Module) describeWorkflow(ctx workflow.Context, workflowID, runID string) (*WorkflowDescription, error) {
	if strings.TrimSpace(workflowID) == "" || strings.TrimSpace(runID) == "" {
		return nil, errors.New("workflow_id and run_id are required")
	}
	return tm.describeWorkflowFn(ctx, describeWorkflowArgs{WorkflowID: workflowID, RunID: runID}).Get(ctx)
}

func (tm *Module) listWorkflows(
	ctx workflow.Context,
	scriptWorkflowName, status, startedAfter, startedBefore, closedAfter, closedBefore, clusterID, hostname string,
	pageSize int,
	pageToken string,
) ([]*WorkflowExecution, string, error) {
	args := listWorkflowsArgs{
		ScriptWorkflowName: scriptWorkflowName,
		Status:             status,
		StartedAfter:       startedAfter,
		StartedBefore:      startedBefore,
		ClosedAfter:        closedAfter,
		ClosedBefore:       closedBefore,
		ClusterID:          clusterID,
		Hostname:           hostname,
		PageSize:           pageSize,
		PageToken:          pageToken,
	}
	page, err := tm.listWorkflowsFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, "", err
	}
	return page.Executions, page.NextPageToken, nil
}

func (a *activities) describeWorkflow(ctx context.Context, args describeWorkflowArgs) (*WorkflowDescription, error) {
	if _, err := visibilityTenant(ctx); err != nil {
		return nil, err
	}
	return describeRun(ctx, activity.GetClient(ctx), args)
}

func (a *activities) listWorkflows(ctx context.Context, args listWorkflowsArgs) (*workflowPage, error) {
	tenantUUID, err := visibilityTenant(ctx)
	if err != nil {
		return nil, err
	}
	return listRuns(ctx, activity.GetClient(ctx), tenantUUID, args)
}

func visibilityTenant(ctx context.Context) (uuid.UUID, error) {
	id := tenantcontext.UUIDFromActivityContext(ctx)
	if id == nil {
		return uuid.Nil, temporal.NewNonRetryableApplicationError("workflow visibility requires a tenant", "missing_tenant", nil)
	}
	return *id, nil
}

func currentWorkflowInfo(ctx workflow.Context) (map[string]any, error) {
	info := workflow.GetInfo(ctx)
	var parent, root workflow.Execution
	if info.ParentWorkflowExecution != nil {
		parent = *info.ParentWorkflowExecution
	}
	if info.RootWorkflowExecution != nil {
		root = *info.RootWorkflowExecution
	}
	return map[string]any{
		"workflow_id":                info.WorkflowExecution.ID,
		"run_id":                     info.WorkflowExecution.RunID,
		"workflow_type":              info.WorkflowType.Name,
		"first_run_id":               info.FirstRunID,
		"original_run_id":            info.OriginalRunID,
		"continued_execution_run_id": info.ContinuedExecutionRunID,
		"parent_workflow_id":         parent.ID,
		"parent_run_id":              parent.RunID,
		"root_workflow_id":           root.ID,
		"root_run_id":                root.RunID,
		"start_time":                 info.WorkflowStartTime,
		"attempt":                    info.Attempt,
		"task_queue":                 info.TaskQueueName,
		"execution_timeout":          info.WorkflowExecutionTimeout.String(),
		"run_timeout":                info.WorkflowRunTimeout.String(),
	}, nil
}

func describeRun(ctx context.Context, tc client.Client, args describeWorkflowArgs) (*WorkflowDescription, error) {
	resp, err := core.DescribeWorkflowExecutionForTenant(ctx, tc, args.WorkflowID, args.RunID)
	if err != nil {
		if errors.Is(err, core.ErrWorkflowNotInTenant) || core.IsUnresolvedWorkflowTarget(err) {
			return nil, temporal.NewNonRetryableApplicationError("workflow not found", "not_found", nil)
		}
		return nil, err
	}
	info := resp.WorkflowExecutionInfo
	if info.GetExecution().GetWorkflowId() != args.WorkflowID || info.GetExecution().GetRunId() != args.RunID {
		return nil, errors.New("Temporal returned a different workflow execution")
	}
	d := &WorkflowDescription{
		WorkflowExecution:    executionSummary(info),
		HistoryLength:        info.HistoryLength,
		HistorySizeBytes:     info.HistorySizeBytes,
		PendingActivityCount: len(resp.PendingActivities),
		PendingChildCount:    len(resp.PendingChildren),
		PendingWorkflowTask:  resp.PendingWorkflowTask != nil,
	}
	if extended := resp.WorkflowExtendedInfo; extended != nil {
		d.CancelRequested = &extended.CancelRequested
	}
	return d, nil
}

func executionSummary(info *workflowpb.WorkflowExecutionInfo) WorkflowExecution {
	name, _ := core.WorkflowKeywordSearchAttribute(info, core.SearchAttributeScriptWorkflowName)
	return WorkflowExecution{
		WorkflowID:         info.GetExecution().GetWorkflowId(),
		RunID:              info.GetExecution().GetRunId(),
		FirstRunID:         info.FirstRunId,
		WorkflowType:       info.GetType().GetName(),
		ScriptWorkflowName: name,
		Status:             info.Status.String(),
		ParentWorkflowID:   info.ParentExecution.GetWorkflowId(),
		ParentRunID:        info.ParentExecution.GetRunId(),
		RootWorkflowID:     info.RootExecution.GetWorkflowId(),
		RootRunID:          info.RootExecution.GetRunId(),
		StartTime:          optionalTime(info.StartTime),
		ExecutionTime:      optionalTime(info.ExecutionTime),
		CloseTime:          optionalTime(info.CloseTime),
	}
}

func optionalTime(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	t := ts.AsTime()
	return &t
}

func listRuns(ctx context.Context, tc temporalutil.WorkflowLister, tenantUUID uuid.UUID, args listWorkflowsArgs) (*workflowPage, error) {
	req, err := visibilityRequest(tenantUUID, args)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "invalid_filter", nil)
	}
	resp, err := tc.ListWorkflow(ctx, req)
	if err != nil {
		return nil, err
	}
	page := &workflowPage{}
	for _, info := range resp.Executions {
		if !core.WorkflowExecutionMatchesTenant(info, tenantUUID) {
			continue
		}
		if info.GetExecution().GetWorkflowId() == "" || info.GetExecution().GetRunId() == "" {
			return nil, errors.New("Temporal returned a workflow without execution IDs")
		}
		summary := executionSummary(info)
		page.Executions = append(page.Executions, &summary)
	}
	if len(resp.NextPageToken) > 0 {
		fingerprint := sha256.Sum256([]byte(req.Query))
		page.NextPageToken = base64.RawURLEncoding.EncodeToString(append(fingerprint[:], resp.NextPageToken...))
	}
	return page, nil
}

func visibilityRequest(tenantUUID uuid.UUID, args listWorkflowsArgs) (*workflowservice.ListWorkflowExecutionsRequest, error) {
	if args.PageSize < 1 || args.PageSize > 100 {
		return nil, errors.New("page_size must be between 1 and 100")
	}
	tenantClause := core.WorkflowTenantVisibilityQueryClause(tenantUUID)
	if tenantUUID == tenant.DefaultTenantUUID {
		tenantClause = fmt.Sprintf("(TenantUUID = '%s' OR TenantUUID IS NULL)", tenantUUID)
	}
	clauses := []string{"WorkflowType = '" + core.ScriptWorkflowName + "'", tenantClause}
	for _, field := range []struct{ name, value string }{
		{core.SearchAttributeScriptWorkflowName, args.ScriptWorkflowName},
		{core.SearchAttributeClusterID, args.ClusterID},
		{core.SearchAttributeHostname, args.Hostname},
	} {
		if field.value != "" {
			clauses = append(clauses, fmt.Sprintf("%s = '%s'", field.name, temporalutil.EscapeVisibilityValue(field.value)))
		}
	}
	if args.Status != "" {
		status, err := enums.WorkflowExecutionStatusFromString(args.Status)
		if err != nil || status == enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED {
			return nil, errors.New("invalid workflow status")
		}
		clauses = append(clauses, fmt.Sprintf("ExecutionStatus = '%s'", status.String()))
	}
	for _, window := range []struct{ name, after, before string }{
		{"StartTime", args.StartedAfter, args.StartedBefore}, {"CloseTime", args.ClosedAfter, args.ClosedBefore},
	} {
		var after time.Time
		if window.after != "" {
			t, err := time.Parse(time.RFC3339Nano, window.after)
			if err != nil {
				return nil, fmt.Errorf("invalid %s lower bound: %w", window.name, err)
			}
			after = t
			clauses = append(clauses, fmt.Sprintf("%s >= '%s'", window.name, t.UTC().Format(time.RFC3339Nano)))
		}
		if window.before != "" {
			t, err := time.Parse(time.RFC3339Nano, window.before)
			if err != nil {
				return nil, fmt.Errorf("invalid %s upper bound: %w", window.name, err)
			}
			if window.after != "" && !after.Before(t) {
				return nil, fmt.Errorf("%s lower bound must precede upper bound", window.name)
			}
			clauses = append(clauses, fmt.Sprintf("%s < '%s'", window.name, t.UTC().Format(time.RFC3339Nano)))
		}
	}
	req := &workflowservice.ListWorkflowExecutionsRequest{
		Query:    strings.Join(clauses, " AND "),
		PageSize: int32(args.PageSize),
	}
	// Detect accidental reuse across scans. Every page still enforces tenant ownership.
	if args.PageToken != "" {
		data, err := base64.RawURLEncoding.DecodeString(args.PageToken)
		fingerprint := sha256.Sum256([]byte(req.Query))
		if err != nil || len(data) <= len(fingerprint) || !bytes.Equal(data[:len(fingerprint)], fingerprint[:]) {
			return nil, errors.New("invalid page_token for these filters")
		}
		req.NextPageToken = data[len(fingerprint):]
	}
	return req, nil
}
