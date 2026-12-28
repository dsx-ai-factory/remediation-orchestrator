// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func readTickFacts(ctx context.Context, tc client.Client, scope pipeline.PipelineScope) (touchless.TickFacts, error) {
	schedules, ids, err := readTickSchedules(ctx, tc, scope)
	if err != nil || len(ids) == 0 {
		return touchless.TickFacts{Schedules: schedules}, err
	}
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = "'" + temporalutil.EscapeVisibilityValue(id) + "'"
	}
	startedBy := fmt.Sprintf("TemporalScheduledById IN (%s)", strings.Join(quoted, ", "))
	running, err := readRunningTicks(ctx, tc, startedBy)
	if err != nil {
		return touchless.TickFacts{}, err
	}
	lastClosed, err := readLastClosedTick(ctx, tc, startedBy)
	if err != nil {
		return touchless.TickFacts{}, err
	}
	return touchless.TickFacts{Schedules: schedules, Running: running, LastClosed: lastClosed}, nil
}

func readTickSchedules(ctx context.Context, tc client.Client, scope pipeline.PipelineScope) ([]touchless.TickSchedule, []string, error) {
	iter, err := tc.ScheduleClient().List(ctx, client.ScheduleListOptions{
		Query: fmt.Sprintf("%s = '%s'", core.SearchAttributeScriptWorkflowName,
			temporalutil.EscapeVisibilityValue(scope.ScriptName+"/"+scope.EntrypointName)),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list schedules: %w", err)
	}
	var schedules []touchless.TickSchedule
	var ids []string
	identity := tenantcontext.ExecutionTenantIdentityFromContext(ctx)
	for iter.HasNext() {
		listed, err := iter.Next()
		if err != nil {
			return nil, nil, fmt.Errorf("list schedules: %w", err)
		}
		name, owned := core.ScheduleOriginalIDForTenant(listed.ID, identity.TenantUUID, identity.TenantID)
		if !owned {
			continue
		}
		description, err := describeTickSchedule(ctx, tc, listed.ID)
		if err != nil {
			return nil, nil, err
		}
		if description == nil {
			continue
		}
		schedule := touchless.TickSchedule{Name: name, Paused: description.Schedule.State.Paused}
		if upcoming := description.Info.NextActionTimes; len(upcoming) > 0 {
			schedule.NextTickAt = upcoming[0]
		}
		schedules = append(schedules, schedule)
		ids = append(ids, listed.ID)
	}
	return schedules, ids, nil
}

func describeTickSchedule(ctx context.Context, tc client.Client, id string) (*client.ScheduleDescription, error) {
	description, err := tc.ScheduleClient().GetHandle(ctx, id).Describe(ctx)
	var notFound *serviceerror.NotFound
	if errors.As(err, &notFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("describe schedule %s: %w", id, err)
	}
	return description, nil
}

func readRunningTicks(ctx context.Context, tc client.Client, startedBy string) ([]touchless.RunningTick, error) {
	listed, err := temporalutil.ListAllWorkflowExecutions(ctx, tc, startedBy+" AND ExecutionStatus = 'Running'")
	if err != nil {
		return nil, fmt.Errorf("list running ticks: %w", err)
	}
	var ticks []touchless.RunningTick
	for _, execution := range listed {
		if !ownsTick(ctx, execution) {
			continue
		}
		run := execution.GetExecution()
		description, err := tc.DescribeWorkflowExecution(ctx, run.GetWorkflowId(), run.GetRunId())
		if err != nil {
			return nil, fmt.Errorf("describe tick %s: %w", run.GetWorkflowId(), err)
		}
		// a tick that closed since the listing has no pending task and reads as attempt 0
		tick := touchless.RunningTick{
			WorkflowID: run.GetWorkflowId(),
			RunID:      run.GetRunId(),
			Attempt:    description.GetPendingWorkflowTask().GetAttempt(),
		}
		if tick.Stuck() {
			cause, recovered, err := readFailedCause(ctx, tc, run)
			if err != nil {
				return nil, err
			}
			if recovered {
				continue
			}
			tick.FailedCause = cause
		}
		ticks = append(ticks, tick)
	}
	return ticks, nil
}

func readFailedCause(ctx context.Context, tc client.Client, run *common.WorkflowExecution) (cause enums.WorkflowTaskFailedCause, recovered bool, err error) {
	err = visitHistoryNewestFirst(ctx, tc, run, func(event *historypb.HistoryEvent) bool {
		switch event.GetEventType() {
		case enums.EVENT_TYPE_WORKFLOW_TASK_FAILED:
			cause = event.GetWorkflowTaskFailedEventAttributes().GetCause()
			return false
		case enums.EVENT_TYPE_WORKFLOW_TASK_TIMED_OUT:
			return false
		case enums.EVENT_TYPE_WORKFLOW_TASK_COMPLETED:
			// the retry succeeded after the tick was described
			recovered = true
			return false
		default:
			return true
		}
	})
	return cause, recovered, err
}

func readLastClosedTick(ctx context.Context, tc client.Client, startedBy string) (*touchless.ClosedTick, error) {
	// visibility returns the latest closes first, so one page holds the newest
	response, err := tc.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
		Query:    startedBy + " AND ExecutionStatus != 'Running'",
		PageSize: 10,
	})
	if err != nil {
		return nil, fmt.Errorf("list closed ticks: %w", err)
	}
	owned := slices.DeleteFunc(response.GetExecutions(), func(execution *workflowpb.WorkflowExecutionInfo) bool {
		return !ownsTick(ctx, execution)
	})
	if len(owned) == 0 {
		return nil, nil
	}
	latest := slices.MaxFunc(owned, func(a, b *workflowpb.WorkflowExecutionInfo) int {
		return a.GetCloseTime().AsTime().Compare(b.GetCloseTime().AsTime())
	})
	tick := &touchless.ClosedTick{
		WorkflowID: latest.GetExecution().GetWorkflowId(),
		Status:     latest.GetStatus(),
		ClosedAt:   latest.GetCloseTime().AsTime(),
	}
	if tick.Status != enums.WORKFLOW_EXECUTION_STATUS_TERMINATED {
		return tick, nil
	}
	err = visitHistoryNewestFirst(ctx, tc, latest.GetExecution(), func(event *historypb.HistoryEvent) bool {
		terminated := event.GetWorkflowExecutionTerminatedEventAttributes()
		tick.Reason, tick.Identity = terminated.GetReason(), terminated.GetIdentity()
		return false
	})
	return tick, err
}

func ownsTick(ctx context.Context, execution *workflowpb.WorkflowExecutionInfo) bool {
	return core.WorkflowExecutionMatchesTenant(execution, tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID))
}

// visitHistoryNewestFirst reads from the end because a stuck tick's history can be long
func visitHistoryNewestFirst(ctx context.Context, tc client.Client, run *common.WorkflowExecution, visit func(*historypb.HistoryEvent) bool) error {
	request := &workflowservice.GetWorkflowExecutionHistoryReverseRequest{
		Namespace:       activity.GetInfo(ctx).WorkflowNamespace,
		Execution:       run,
		MaximumPageSize: 20,
	}
	for {
		response, err := tc.WorkflowService().GetWorkflowExecutionHistoryReverse(ctx, request)
		if err != nil {
			return fmt.Errorf("read history of tick %s: %w", run.GetWorkflowId(), err)
		}
		for _, event := range response.GetHistory().GetEvents() {
			if !visit(event) {
				return nil
			}
		}
		if len(response.GetNextPageToken()) == 0 {
			return nil
		}
		request.NextPageToken = response.GetNextPageToken()
	}
}
