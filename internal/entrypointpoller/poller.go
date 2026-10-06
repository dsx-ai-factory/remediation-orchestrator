// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package entrypointpoller

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// GetEntrypointsFunc fetches entrypoints of a given type within a workflow context.
type GetEntrypointsFunc func(ctx workflow.Context, et scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error)

// ExecuteWorkflowFunc starts a script workflow from within a parent workflow.
type ExecuteWorkflowFunc func(ctx workflow.Context, req core.WorkflowExecutionRequest) (workflowID string, runID string, err error)

// Poller encapsulates the configuration for an entrypoint poller, replacing the
// monolithic core.RegisterEntrypointPoller that required *core.Maestro.
//
// A module creates a Poller in its constructor, registers its workflow via
// w.RegisterWorkflow(poller.WorkflowName(), poller.Workflow()), and returns
// poller.ScheduleSpec(taskQueue) from its ScheduleSpecs method.
type Poller struct {
	moduleName      string
	entrypointType  scriptrt.EntrypointType
	filter          core.EntrypointFilterFunc
	pollingInterval time.Duration
	getEntrypoints  GetEntrypointsFunc
	executeWorkflow ExecuteWorkflowFunc
	taskQueue       string
}

func New(
	moduleName string,
	et scriptrt.EntrypointType,
	filter core.EntrypointFilterFunc,
	pollingInterval time.Duration,
	getEntrypoints GetEntrypointsFunc,
	executeWorkflow ExecuteWorkflowFunc,
	taskQueue string,
) *Poller {
	return &Poller{
		moduleName:      moduleName,
		entrypointType:  et,
		filter:          filter,
		pollingInterval: pollingInterval,
		getEntrypoints:  getEntrypoints,
		executeWorkflow: executeWorkflow,
		taskQueue:       taskQueue,
	}
}

// WorkflowName returns the canonical workflow name for this poller.
func (p *Poller) WorkflowName() string {
	return fmt.Sprintf("%s/%s_poller", p.moduleName, p.entrypointType)
}

// Workflow returns the workflow function to register on a worker.
func (p *Poller) Workflow() func(workflow.Context) error {
	moduleName := p.moduleName
	entrypointType := string(p.entrypointType)
	et := p.entrypointType
	filter := p.filter
	getEntrypoints := p.getEntrypoints
	executeWorkflow := p.executeWorkflow
	taskQueue := p.taskQueue

	return func(wctx workflow.Context) error {
		childWorkflowTaskQueue := taskQueue
		if childWorkflowTaskQueue == "" {
			childWorkflowTaskQueue = workflow.GetInfo(wctx).TaskQueueName
		}

		recordPollerRun(wctx, moduleName, entrypointType, "run_start")

		entrypoints, err := getEntrypoints(wctx, et)
		if err != nil {
			return fmt.Errorf("failed to get entrypoints: %w", err)
		}
		recordCandidates(wctx, moduleName, entrypointType, int64(len(entrypoints)))

		result, err := filter(wctx, core.EntrypointFilterArgs{Entrypoints: entrypoints})
		if err != nil {
			return fmt.Errorf("failed to filter entrypoints: %w", err)
		}
		recordFiltered(wctx, moduleName, entrypointType, int64(len(result.Filtered)), result.GlobalDedupe)

		var errs []error
		for _, filtered := range result.Filtered {
			e := filtered.Entrypoint
			recordWorkflowStarted(wctx, moduleName, entrypointType, e.ScriptName(), e.WorkflowName(), e.Name(), result.GlobalDedupe)

			req := core.NewEntrypointWorkflowExecutionRequestFromWorkflow(wctx, childWorkflowTaskQueue, filtered, result.GlobalDedupe)

			if _, _, err = executeWorkflow(wctx, req); err != nil {
				if errors.Is(err, core.ErrWorkflowAlreadyExists) || errors.Is(err, core.ErrEntrypointDisabled) || errors.Is(err, core.ErrMaxConcurrencyExceeded) || errors.Is(err, core.ErrCircuitBreakerOpen) {
					errorKind := categorizeIgnoredError(err)
					recordWorkflowConcluded(wctx, moduleName, entrypointType, e.ScriptName(), e.WorkflowName(), e.Name(), "ignored", result.GlobalDedupe)
					recordIgnoredError(wctx, moduleName, entrypointType, errorKind)
					workflow.GetLogger(wctx).Info("ignoring error for entrypoint", "entrypoint", e.Name(), "error", err)
					continue
				}
				errs = append(errs, fmt.Errorf("failed to start workflow for entrypoint %s: %w", req.WorkflowID, err))
				continue
			}
			recordWorkflowConcluded(wctx, moduleName, entrypointType, e.ScriptName(), e.WorkflowName(), e.Name(), "success", result.GlobalDedupe)
		}

		if len(errs) > 0 {
			return errors.Join(errs...)
		}

		recordPollerRun(wctx, moduleName, entrypointType, "success")
		return nil
	}
}

// ScheduleSpec returns the Temporal schedule options for this poller.
func (p *Poller) ScheduleSpec(taskQueue string) client.ScheduleOptions {
	scheduleID := "schedule_" + p.WorkflowName()
	return client.ScheduleOptions{
		ID: scheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: p.pollingInterval}},
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        scheduleID,
			Workflow:  p.WorkflowName(),
			TaskQueue: taskQueue,
		},
	}
}

func categorizeIgnoredError(err error) string {
	switch {
	case errors.Is(err, core.ErrWorkflowAlreadyExists):
		return "workflow_already_exists"
	case errors.Is(err, core.ErrEntrypointDisabled):
		return "entrypoint_disabled"
	case errors.Is(err, core.ErrMaxConcurrencyExceeded):
		return "max_concurrency_exceeded"
	case errors.Is(err, core.ErrCircuitBreakerOpen):
		return "circuit_breaker_open"
	default:
		return "other_ignored"
	}
}

// Metrics — use the same metric names as core.RegisterEntrypointPoller so dashboards
// continue to work. The metrics handler comes from workflow.Context, not Remediation Orchestrator.

func recordPollerRun(ctx workflow.Context, moduleName, entrypointType, result string) {
	workflow.GetMetricsHandler(ctx).
		WithTags(map[string]string{"module_name": moduleName, "entrypoint_type": entrypointType, "result": result}).
		Counter("maestro_entrypoint_poller_runs_total").Inc(1)
}

func recordCandidates(ctx workflow.Context, moduleName, entrypointType string, count int64) {
	if count < 1 {
		return
	}
	workflow.GetMetricsHandler(ctx).
		WithTags(map[string]string{"module_name": moduleName, "entrypoint_type": entrypointType}).
		Counter("maestro_entrypoint_candidates_total").Inc(count)
}

func recordFiltered(ctx workflow.Context, moduleName, entrypointType string, count int64, globalDedupe bool) {
	if count < 1 {
		return
	}
	workflow.GetMetricsHandler(ctx).
		WithTags(map[string]string{"module_name": moduleName, "entrypoint_type": entrypointType, "global_dedupe": strconv.FormatBool(globalDedupe)}).
		Counter("maestro_entrypoint_filtered_total").Inc(count)
}

func recordWorkflowStarted(ctx workflow.Context, moduleName, entrypointType, scriptName, workflowName, entrypointName string, globalDedupe bool) {
	workflow.GetMetricsHandler(ctx).
		WithTags(map[string]string{"module_name": moduleName, "entrypoint_type": entrypointType, "script_name": scriptName, "workflow_name": workflowName, "entrypoint_name": entrypointName, "global_dedupe": strconv.FormatBool(globalDedupe)}).
		Counter("maestro_entrypoint_workflow_started_total").Inc(1)
}

func recordWorkflowConcluded(ctx workflow.Context, moduleName, entrypointType, scriptName, workflowName, entrypointName, result string, globalDedupe bool) {
	workflow.GetMetricsHandler(ctx).
		WithTags(map[string]string{"module_name": moduleName, "entrypoint_type": entrypointType, "script_name": scriptName, "workflow_name": workflowName, "entrypoint_name": entrypointName, "result": result, "global_dedupe": strconv.FormatBool(globalDedupe)}).
		Counter("maestro_entrypoint_workflow_concluded_total").Inc(1)
}

func recordIgnoredError(ctx workflow.Context, moduleName, entrypointType, errorKind string) {
	workflow.GetMetricsHandler(ctx).
		WithTags(map[string]string{"module_name": moduleName, "entrypoint_type": entrypointType, "error_kind": errorKind}).
		Counter("maestro_entrypoint_ignored_errors_total").Inc(1)
}
