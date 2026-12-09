// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package screentestfact queues saved screen test requests for fact-triggered launches.
package screentestfact

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	knowledgestar "github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	ModuleName        = "screentestfact"
	requestedFactName = "requested"
)

// ModuleConfig enables the module when its configuration table is present.
type ModuleConfig struct{}

func (ModuleConfig) Validate() error { return nil }

func init() {
	modules.RegisterConstruct(ModuleName, func(_ *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return NewModule(infra, w)
	})
}

// Module owns saved requests and the controller that launches their callbacks.
type Module struct {
	*orchestration.Controller
	pool                     *pgxpool.Pool
	store                    store.Store
	kg                       knowledge.Graph
	logger                   *slog.Logger
	factCatalog              *knowledgestar.FactCatalog
	tenantWorkflowExecutor   *workflowexec.TenantExecutor
	executeWorkflow          func(context.Context, core.WorkflowExecutionRequest) (client.WorkflowRun, error)
	executeChildWorkflow     func(workflow.Context, core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error)
	queryWorkflowResult      func(workflow.Context, string, string, string, string, bool) (any, error)
	requestScreenTestFn      temporalutil.ExecuteActivityFunc[requestScreenTestArgs, requestScreenTestResult]
	startScreenTestRequestFn temporalutil.ExecuteActivityFunc[startScreenTestRequestArgs, startScreenTestRequestResult]
	loadScreenTestRunFn      temporalutil.ExecuteActivityFunc[loadScreenTestRunArgs, screenTestRequestOptions]
	updateScreenTestRunFn    temporalutil.ExecuteActivityFunc[RunState, struct{}]
}

// NewModule registers the request activities and embedded orchestration controller.
func NewModule(infra modules.Infra, w worker.Worker) (*Module, error) {
	workflowOps := infra.Maestro(w)
	m := &Module{
		pool: infra.Pool, store: infra.Store, kg: knowledge.New(infra.Pool), logger: infra.Logger,
		tenantWorkflowExecutor: workflowexec.MustTenantExecutor(infra.TenantWorkflowExecutor),
		executeChildWorkflow:   workflowOps.ExecuteChildWorkflow,
		queryWorkflowResult:    workflowOps.QueryWorkflowResult,
		executeWorkflow: func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
			return infra.MaestroCtx(ctx, w).ExecuteWorkflow(ctx, req)
		},
	}
	var controllerConfig orchestration.ControllerConfig
	if infra.Pool != nil {
		controllerConfig.Runtime = &orchestration.ControllerRuntime{
			Graph: m.kg, Store: infra.Store, Runs: orchestration.NewRunStore(infra.Pool),
			WorkflowExecutor: infra.TenantWorkflowExecutor,
			ExecuteWorkflow:  m.executeWorkflow,
		}
	}
	var err error
	m.Controller, err = orchestration.NewController(ModuleName, m, w, controllerConfig)
	if err != nil {
		return nil, err
	}
	m.factCatalog, err = knowledgestar.NewFactCatalog(map[string]*knowledge.Fact{
		requestedFactName: {System: ModuleName, Properties: []knowledge.Property{{Type: "fact_type", Value: requestedFactName}}},
	})
	if err != nil {
		return nil, fmt.Errorf("create screentestfact catalog: %w", err)
	}
	// Saving and publishing is one attempt. Publication failures stay visible to the caller.
	m.requestScreenTestFn = temporalutil.RegisterActivity(w, ModuleName, "request_screen_test", m.recordRequestedScreenTest,
		temporalutil.DefaultFastTimeout, temporalutil.WithActivityMaximumAttempts(1))
	m.startScreenTestRequestFn = temporalutil.RegisterActivity(w, ModuleName, "start_screen_test_request", m.startScreenTestRequest,
		temporalutil.DefaultFastTimeout)
	m.loadScreenTestRunFn = temporalutil.RegisterActivity(w, ModuleName, "load_screen_test_run", m.loadScreenTestRun,
		temporalutil.DefaultFastTimeout)
	m.updateScreenTestRunFn = temporalutil.RegisterActivity(w, ModuleName, "update_screen_test_run", m.updateScreenTestRun,
		temporalutil.DefaultFastTimeout)
	w.RegisterWorkflow(RunWorkflowName, m.runScreenTest)
	return m, nil
}

func (m *Module) Name() string { return ModuleName }

func (m *Module) Doc() string {
	return "Save screen test requests and launch them through on_fact callbacks."
}

func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	dict := m.Controller.ToStarDict(s, l)
	dict["facts"] = scriptrt.MakeStarValue("Use screentestfact.facts.requested to match a saved request.", m.factCatalog)
	dict["request_screen_test"] = scriptrt.MakeStarFn(
		"Save the test settings and publish a requested fact. Returns the request ID. Requires a workflow context. A publication error leaves the request saved and is returned to the caller.",
		[]scriptrt.Param{
			{Name: "options", Doc: "Dictionary with script_name, workflow_name, args, and optional script_id. The workflow receives args unchanged and owns the test logic."},
			{Name: "custom_workflow_id_prefix", Doc: "Optional workflow ID prefix.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "request_id", Doc: "UUID of the saved request."}},
		m.requestScreenTest,
	)
	dict["start_requested_screen_test"] = scriptrt.MakeStarFn(
		"Launch one saved request from its on_fact callback. A wrapper tracks the test workflow's identity, status, and outcome. The workflow ID comes from the request ID, so repeated launch attempts use the same workflow ID.",
		[]scriptrt.Param{{Name: "request_id", Doc: "Request UUID from the matched fact's system_key."}},
		[]scriptrt.Return{{Name: "workflow_id", Doc: "ID of the wrapper workflow that runs and tracks the test."}},
		m.startRequestedScreenTest,
	)
	return dict
}

func (m *Module) StarTypes() []scriptrt.StarType { return m.Controller.StarTypes() }

// ScheduleSpecs also works when the loader builds tenant metadata without a database.
func (m *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	const pollWorkflow = ModuleName + "/poll_fact_triggers"
	return []client.ScheduleOptions{{
		ID:      pollWorkflow,
		Spec:    client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Minute}}},
		Action:  &client.ScheduleWorkflowAction{ID: pollWorkflow, Workflow: pollWorkflow, TaskQueue: taskQueue},
		Overlap: enums.SCHEDULE_OVERLAP_POLICY_SKIP,
	}}
}

// FactLaunchSucceeded reports that the callback started; acceptance happens in its activity.
func (m *Module) FactLaunchSucceeded(context.Context, *orchestration.PreparedLaunch, client.WorkflowRun) error {
	return nil
}

// FactLaunchFailed reports that the callback could not start.
func (m *Module) FactLaunchFailed(context.Context, *orchestration.PreparedLaunch, error) error {
	return nil
}
