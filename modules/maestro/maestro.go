// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package maestro

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

const defaultPollingInterval string = "1m"

type activities struct {
	workflowActivities
	cancelFn           temporalutil.ExecuteActivityFunc[cancelWorkflowArgs, cancelWorkflowResult]
	getWorkflowFn      temporalutil.ExecuteActivityFunc[getWorkflowArgs, getWorkflowResult]
	listWorkflowRunsFn temporalutil.ExecuteActivityFunc[listWorkflowRunsArgs, listWorkflowRunsResult]
}

type Module struct {
	activities              activities
	s                       store.Store
	waitForEnabledPollerReg *signalstore.PollerRegistration
}

type ModuleConfig struct {
	PollingInterval string `toml:"polling_interval"`
}

func (m ModuleConfig) Validate() error {
	if m.PollingInterval != "" {
		if _, err := time.ParseDuration(m.PollingInterval); err != nil {
			return fmt.Errorf("Parsing optional polling_interval value for maestro module: %w", err)
		}
	}
	return nil
}

type (
	getWorkflowArgs struct {
		Name   string
		Script string
	}
	getWorkflowResult struct {
		Enabled bool
		Name    string
		Script  string
	}
	listWorkflowRunsArgs   struct{}
	listWorkflowRunsResult struct {
		Runs []workflowRunResult
	}
	workflowRunResult struct {
		WorkflowID  string
		RunID       string
		Name        string
		Script      string
		Status      string
		StartedAt   time.Time
		CompletedAt *time.Time
	}
)

func NewModule(cfg *ModuleConfig, s store.Store, w worker.Worker, signalstoreModule *signalstore.Module, maestro *core.Maestro) (*Module, error) {
	m := &Module{
		activities: activities{},
		s:          s,
	}
	m.activities.getWorkflowFn = temporalutil.RegisterActivity(w, "maestro", "get_workflow", m.getWorkflow, temporalutil.DefaultFastTimeout)
	m.activities.listWorkflowRunsFn = temporalutil.RegisterActivity(w, "maestro", "list_workflow_runs", m.listWorkflowRuns, temporalutil.DefaultFastTimeout)
	m.activities.cancelFn = temporalutil.RegisterActivity(w, "maestro", "cancel_workflow", m.cancelWorkflow, temporalutil.DefaultSlowTimeout)
	m.activities.rt = maestro.Runtime
	ival := cfg.PollingInterval
	if ival == "" {
		ival = defaultPollingInterval
	}
	pollingInterval, err := time.ParseDuration(ival)
	if err != nil {
		return nil, fmt.Errorf("Parsing duration string %s: %w", ival, err)
	}
	m.registerWaitForEnabledPoller(signalstoreModule, w, pollingInterval)
	return m, nil
}

func (wm *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	specs := []client.ScheduleOptions{wm.waitForEnabledPollerReg.ScheduleOptions(taskQueue)}
	return specs
}

func (wm *Module) registerWaitForEnabledPoller(signalstoreModule *signalstore.Module, w worker.Worker, pollingInterval time.Duration) {
	reg := signalstoreModule.RegisterPollerWorkflow(w, "maestro", "wait_for_enabled", wm.waitForEnabledSignalFilter, pollingInterval, nil)
	wm.waitForEnabledPollerReg = reg
	wm.activities.createPollerSignalFn = reg.CreateSignalFn
	wm.activities.removePollerSignalFn = reg.RemoveSignalFn
}

func (wm *Module) waitForEnabledSignalFilter(ctx workflow.Context, args signalstore.SignalFilterArgs) (*signalstore.SignalFilterResult, error) {
	logger := workflow.GetLogger(ctx)
	byWorkflow := make(map[string][]signalstore.Signal)
	for _, sig := range args.Signals {
		logger.Debug(fmt.Sprintf("signal: %+v\n", sig))
		n, hasName := sig.Metadata["name"]
		s, hasScript := sig.Metadata["script"]
		if !hasName || !hasScript {
			continue
		}
		name := n.(string)
		script := s.(string)
		byWorkflow[script+"/"+name] = append(byWorkflow[script+"/"+name], sig)
	}

	var filtered []signalstore.Signal
	keys := workflow.DeterministicKeys(byWorkflow)
	for _, key := range keys {
		signals := byWorkflow[key]
		name, _ := signals[0].Metadata["name"].(string)
		script, _ := signals[0].Metadata["script"].(string)
		wf, err := wm.activities.getWorkflowFn(ctx, getWorkflowArgs{Name: name, Script: script}).Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("getting workflow state for %s/%s: %w", script, name, err)
		}
		if wf.Enabled {
			filtered = append(filtered, signals...)
		}
	}

	return &signalstore.SignalFilterResult{Filtered: filtered}, nil
}

func (wm *Module) Doc() string {
	return "This module provides functionality for working with Remediation Orchestrator workflows."
}

func (wm *Module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A workflow object.", &Workflow{}),
		scriptrt.MakeStarType("A workflow run object.", &WorkflowRun{}),
	}
}

func (wm *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"list_workflow_runs": scriptrt.MakeStarFn(
			"List all running workflow executions.",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "workflow_runs", Doc: "A list of workflow_run objects for each running execution."},
			},
			func(ctx workflow.Context) ([]*WorkflowRun, error) {
				result, err := wm.activities.listWorkflowRunsFn(ctx, listWorkflowRunsArgs{}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("listing workflow runs: %w", err)
				}
				runs := make([]*WorkflowRun, len(result.Runs))
				for i, run := range result.Runs {
					runs[i] = &WorkflowRun{
						WorkflowID:  run.WorkflowID,
						RunID:       run.RunID,
						Name:        run.Name,
						Script:      run.Script,
						Status:      run.Status,
						StartedAt:   run.StartedAt,
						CompletedAt: run.CompletedAt,
						cancelFn:    wm.activities.cancelFn,
					}
				}
				return runs, nil
			},
		),
		"get_workflow": scriptrt.MakeStarFn(
			"Get a registered workflow.",
			[]scriptrt.Param{
				{Name: "script", Doc: "The script of the workflow."},
				{Name: "name", Doc: "The name of the workflow."},
			},
			[]scriptrt.Return{
				{Name: "workflow", Doc: "The workflow object."},
			},
			func(ctx workflow.Context, script, name string) (*Workflow, error) {
				wf, err := wm.activities.getWorkflowFn(ctx, getWorkflowArgs{Name: name, Script: script}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("getting workflow: %w", err)
				}

				return &Workflow{
					Enabled:    wf.Enabled,
					Name:       wf.Name,
					Script:     wf.Script,
					activities: wm.activities.workflowActivities,
				}, nil
			},
		),
	}
}

func (wm *Module) listWorkflowRuns(ctx context.Context, _ listWorkflowRunsArgs) (*listWorkflowRunsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rows, err := wm.s.GetRunningWorkflowRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing workflow runs: %w", err)
	}
	result := &listWorkflowRunsResult{Runs: make([]workflowRunResult, len(rows))}
	for i, run := range rows {
		name := ""
		if run.WorkflowName != nil {
			name = *run.WorkflowName
		}
		result.Runs[i] = workflowRunResult{
			WorkflowID:  run.WorkflowID,
			RunID:       run.RunID,
			Name:        name,
			Script:      run.ScriptName,
			Status:      run.Status,
			StartedAt:   run.StartedAt,
			CompletedAt: run.CompletedAt,
		}
	}
	return result, nil
}

func (wm *Module) cancelWorkflow(ctx context.Context, args cancelWorkflowArgs) (*cancelWorkflowResult, error) {
	const pollInterval = 3 * time.Second

	tc := activity.GetClient(ctx)
	if err := tc.CancelWorkflow(ctx, args.WorkflowID, args.RunID); err != nil {
		return nil, fmt.Errorf("canceling workflow %s: %w", args.WorkflowID, err)
	}

	if args.TerminateAfter <= 0 {
		return &cancelWorkflowResult{}, nil
	}

	deadline := time.Now().Add(args.TerminateAfter)
	for time.Now().Before(deadline) {
		desc, err := tc.DescribeWorkflowExecution(ctx, args.WorkflowID, args.RunID)
		if err != nil {
			return nil, fmt.Errorf("describing workflow %s while waiting for termination: %w", args.WorkflowID, err)
		}
		if desc.WorkflowExecutionInfo.Status != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
			return &cancelWorkflowResult{}, nil
		}
		activity.RecordHeartbeat(ctx, fmt.Sprintf("waiting for %s to terminate", args.WorkflowID))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollInterval):
		}
	}

	if err := tc.TerminateWorkflow(ctx, args.WorkflowID, args.RunID, "termination deadline exceeded"); err != nil {
		return nil, fmt.Errorf("terminating workflow %s after deadline: %w", args.WorkflowID, err)
	}
	return &cancelWorkflowResult{}, nil
}

func (wm *Module) getWorkflow(ctx context.Context, args getWorkflowArgs) (*getWorkflowResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	wf, err := wm.s.GetWorkflow(ctx, args.Script, args.Name)
	if err != nil {
		return nil, fmt.Errorf("Getting workflow with name %s in script %s: %w", args.Name, args.Script, err)
	}

	return &getWorkflowResult{Enabled: wf.DisabledAt == nil, Name: wf.WorkflowName, Script: wf.ScriptName}, nil
}
