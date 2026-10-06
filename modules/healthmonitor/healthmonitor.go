// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package healthmonitor

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const (
	monitorWorkflowName      = "healthmonitor/monitor"
	monitorEntrypointType    = scriptrt.EntrypointType("health_monitor_dependency")
	monitorEntrypointOptsKey = "healthmonitor_config"
	// Callback entrypoint types for health state transitions.
	entrypointTypeOnHealthAlert = scriptrt.EntrypointType("on_health_alert")
	entrypointTypeOnHealthClear = scriptrt.EntrypointType("on_health_clear")
	// Metrics for the health monitor.
	metricHealthmonitorTotalProbes   = "healthmonitor_total_probe_count"
	metricHealthmonitorProbeFailures = "healthmonitor_probe_failure_count"
)

type Module struct {
	w                      worker.Worker
	tc                     client.Client
	getEntrypoints         func(workflow.Context, scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error)
	executeChildWorkflow   func(workflow.Context, core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error)
	queryWorkflowResult    func(workflow.Context, string, string, string, string, bool) (any, error)
	store                  store.Store
	temporalUIBaseURL      string
	logger                 *slog.Logger
	tenantWorkflowExecutor *workflowexec.TenantExecutor
	scheduleTenant         identity.TenantIdentity

	setDependencyStatusFn temporalutil.ExecuteActivityFunc[setDependencyStatusArgs, setDependencyStatusResult]
	getDependencyStatusFn temporalutil.ExecuteActivityFunc[getDependencyStatusArgs, getDependencyStatusResult]
}

type monitorEntrypointConfig struct {
	DependencyName string
	ClusterID      string
	Interval       time.Duration
	DownThreshold  int
	UpThreshold    int
}

// healthCallbackSpecOpts are stored on callback entrypoints to scope them to a dependency/cluster.
type healthCallbackSpecOpts struct {
	DependencyName string
	ClusterID      string
}

func (m *Module) getMonitorEntrypoint(ctx workflow.Context, entrypointName string) (*scriptrt.Entrypoint, error) {
	entrypoints, err := m.getEntrypoints(ctx, monitorEntrypointType)
	if err != nil {
		return nil, err
	}
	for _, ep := range entrypoints {
		if ep.Name() == entrypointName {
			return ep, nil
		}
	}
	return nil, fmt.Errorf("health monitor entrypoint %s not found", entrypointName)
}

func NewModule(
	w worker.Worker,
	tc client.Client,
	s store.Store,
	getEntrypoints func(workflow.Context, scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error),
	executeChildWorkflow func(workflow.Context, core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error),
	queryWorkflowResult func(workflow.Context, string, string, string, string, bool) (any, error),
	logger *slog.Logger,
	temporalUIBaseURL string,
	tenantWorkflowExecutor *workflowexec.TenantExecutor,
	scheduleTenant identity.TenantIdentity,
) (*Module, error) {
	if tenantWorkflowExecutor == nil {
		return nil, fmt.Errorf("workflow executor is required")
	}
	mod := &Module{
		w:                      w,
		tc:                     tc,
		getEntrypoints:         getEntrypoints,
		executeChildWorkflow:   executeChildWorkflow,
		queryWorkflowResult:    queryWorkflowResult,
		store:                  s,
		temporalUIBaseURL:      temporalUIBaseURL,
		logger:                 logger,
		tenantWorkflowExecutor: tenantWorkflowExecutor,
		scheduleTenant:         scheduleTenant,
	}

	mod.setDependencyStatusFn = temporalutil.RegisterActivity(w, "healthmonitor", "set_dependency_status", mod.setDependencyStatus, temporalutil.DefaultFastTimeout)
	mod.getDependencyStatusFn = temporalutil.RegisterActivity(w, "healthmonitor", "get_dependency_status", mod.getDependencyStatus, temporalutil.DefaultFastTimeout)

	w.RegisterWorkflow(monitorWorkflowName, mod.monitorWorkflow)

	return mod, nil
}

func monitorScheduleRequest(entrypointName string, interval time.Duration, taskQueue string) workflowexec.TenantScheduleRequest {
	scheduleID := fmt.Sprintf("%s_schedule", entrypointName)
	args := &MonitorWorkflowArgs{EntrypointName: entrypointName}
	return workflowexec.TenantScheduleRequest{
		ID:       workflowexec.LogicalID(scheduleID),
		ActionID: workflowexec.LogicalID(entrypointName),
		Options: client.ScheduleOptions{
			Spec: client.ScheduleSpec{
				Intervals: []client.ScheduleIntervalSpec{
					{Every: interval},
				},
			},
			Action: &client.ScheduleWorkflowAction{
				Workflow:  monitorWorkflowName,
				TaskQueue: taskQueue,
				Args:      []any{args},
			},
		},
	}
}

func contextForTenant(tenantIdentity identity.TenantIdentity) context.Context {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantIdentity.TenantUUID)
	return tenantcontext.WithTenantIDInContext(ctx, tenantIdentity.TenantID)
}

func (m *Module) createMonitorSchedule(entrypointName string, interval time.Duration) error {
	_, err := m.tenantWorkflowExecutor.CreateOrUpdateSchedule(
		contextForTenant(m.scheduleTenant),
		m.tc,
		monitorScheduleRequest(entrypointName, interval, m.w.TaskQueue()),
	)
	if err != nil {
		scheduleID := fmt.Sprintf("%s_schedule", entrypointName)
		return fmt.Errorf("failed to create or update monitor schedule %s: %w", scheduleID, err)
	}
	return nil
}

func (m *Module) Doc() string {
	return "Health Monitor module: register dependency health checks and manage up/down state."
}

func (m *Module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{}
}

func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"register_dependency": scriptrt.MakeStarFn(
			"Register and start a dependency health monitor workflow. Pass workflow pointers for probe and callbacks.",
			[]scriptrt.Param{
				{Name: "name", Doc: "Dependency name (e.g., 'slurm')"},
				{Name: "cluster_id", Doc: "Cluster identifier"},
				{Name: "probe_workflow", Doc: "Workflow pointer for a Starlark workflow that returns True when healthy"},
				{Name: "interval", Doc: "Probe interval, e.g., '30s'"},
				{Name: "down_threshold", Doc: "Consecutive failures to mark DOWN"},
				{Name: "up_threshold", Doc: "Consecutive successes to mark UP"},
				{Name: "on_alert_workflow", Doc: "Workflow pointer invoked on entering DOWN (or None)"},
				{Name: "on_clear_workflow", Doc: "Workflow pointer invoked on returning to UP (or None)"},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread,
				name string,
				clusterID string,
				probeWf *workflows.Workflow,
				interval string,
				downThreshold int,
				upThreshold int,
				onAlertWf *workflows.Workflow,
				onClearWf *workflows.Workflow,
			) error {
				// This should be called at top-level, not in a workflow
				if _, ok := scriptrt.TemporalWorkflowContextFromThread(t); ok {
					return fmt.Errorf("healthmonitor.register_dependency cannot be called within a Temporal workflow - call it at script top-level")
				}
				if probeWf == nil || probeWf.Spec == nil {
					return fmt.Errorf("probe_workflow must be a valid workflow pointer")
				}

				entrypointName := fmt.Sprintf("healthmonitor_%s_%s", clusterID, name)
				probeInterval, err := time.ParseDuration(interval)
				if err != nil {
					return fmt.Errorf("invalid probe interval %q: %w", interval, err)
				}
				if probeInterval <= 0 {
					return fmt.Errorf("probe interval must be positive, got %v", probeInterval)
				}
				if probeInterval < time.Second {
					return fmt.Errorf("probe interval must be at least 1 second (Temporal schedule limitation), got %v", probeInterval)
				}
				if downThreshold <= 0 {
					return fmt.Errorf("down_threshold must be positive, got %d", downThreshold)
				}
				if upThreshold <= 0 {
					return fmt.Errorf("up_threshold must be positive, got %d", upThreshold)
				}

				config := monitorEntrypointConfig{
					DependencyName: name,
					ClusterID:      clusterID,
					Interval:       probeInterval,
					DownThreshold:  downThreshold,
					UpThreshold:    upThreshold,
				}
				opts := map[string]any{
					monitorEntrypointOptsKey: config,
				}

				if err := core.RegisterEntrypoint(s, probeWf.Spec, entrypointName, monitorEntrypointType, nil, opts); err != nil {
					return fmt.Errorf("failed to register health monitor entrypoint %s: %w", entrypointName, err)
				}

				// Also register alert/clear callbacks as entrypoints, scoped by dependency/cluster,
				// so the orchestration workflow can discover and execute them as child workflows.
				cbOpts := map[string]any{
					"opts": healthCallbackSpecOpts{
						DependencyName: name,
						ClusterID:      clusterID,
					},
				}
				if onAlertWf != nil && onAlertWf.Spec != nil {
					alertName := fmt.Sprintf("%s_on_alert", entrypointName)
					if err := core.RegisterEntrypoint(s, onAlertWf.Spec, alertName, entrypointTypeOnHealthAlert, nil, cbOpts); err != nil {
						return fmt.Errorf("failed to register on_alert callback %s: %w", alertName, err)
					}
				}
				if onClearWf != nil && onClearWf.Spec != nil {
					clearName := fmt.Sprintf("%s_on_clear", entrypointName)
					if err := core.RegisterEntrypoint(s, onClearWf.Spec, clearName, entrypointTypeOnHealthClear, nil, cbOpts); err != nil {
						return fmt.Errorf("failed to register on_clear callback %s: %w", clearName, err)
					}
				}

				if !s.IsValidationSession() {
					if err := m.createMonitorSchedule(entrypointName, probeInterval); err != nil {
						return fmt.Errorf("failed to create monitor schedule %s: %w", entrypointName, err)
					}
				}

				return nil
			},
			scriptrt.AllowDuringValidation(),
		),
	}
}

type (
	setDependencyStatusArgs struct {
		DependencyName string
		ClusterID      string
		IsDown         bool
		Failures       int
		Successes      int
	}
	setDependencyStatusResult struct{}
)

func (m *Module) setDependencyStatus(ctx context.Context, args setDependencyStatusArgs) (*setDependencyStatusResult, error) {
	if err := m.store.SetDependencyStatus(ctx, args.DependencyName, args.ClusterID, args.IsDown, args.Failures, args.Successes); err != nil {
		return nil, err
	}
	return &setDependencyStatusResult{}, nil
}

type (
	getDependencyStatusArgs struct {
		DependencyName string
		ClusterID      string
	}
	getDependencyStatusResult struct {
		IsDown    bool
		Failures  int
		Successes int
	}
)

func (m *Module) getDependencyStatus(ctx context.Context, args getDependencyStatusArgs) (*getDependencyStatusResult, error) {
	isDown, failures, successes, err := m.store.GetDependencyStatus(ctx, args.DependencyName, args.ClusterID)
	if err != nil {
		return nil, err
	}
	return &getDependencyStatusResult{
		IsDown:    isDown,
		Failures:  failures,
		Successes: successes,
	}, nil
}

// MonitorWorkflowArgs contains arguments for the health monitor workflow.
type MonitorWorkflowArgs struct {
	EntrypointName string
}

func (m *Module) monitorWorkflow(ctx workflow.Context, args *MonitorWorkflowArgs) error {
	if args == nil || args.EntrypointName == "" {
		return fmt.Errorf("monitor workflow requires entrypoint name")
	}

	entrypoint, err := m.getMonitorEntrypoint(ctx, args.EntrypointName)
	if err != nil {
		return err
	}

	config, err := scriptrt.GetEntrypointOpt[monitorEntrypointConfig](entrypoint, monitorEntrypointOptsKey)
	if err != nil {
		return fmt.Errorf("failed to load monitor config for %s: %w", args.EntrypointName, err)
	}
	cfg := *config

	// Activity options
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 1 * time.Minute,
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	// Metrics handler with tags for dependency and cluster
	metrics := workflow.GetMetricsHandler(ctx).WithTags(map[string]string{
		"dependency": cfg.DependencyName,
		"cluster":    cfg.ClusterID,
	})

	// Initialize state from store
	res, err := m.getDependencyStatusFn(ctx, getDependencyStatusArgs{DependencyName: cfg.DependencyName, ClusterID: cfg.ClusterID}).Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get dependency status: %w", err)
	}
	currentDown := res.IsDown
	failures := res.Failures
	successes := res.Successes

	commit := func(nextDown bool) {
		workflow.GetLogger(ctx).Info("healthmonitor: commit requested", "nextDown", nextDown, "currentDown", currentDown)
		if nextDown == currentDown {
			workflow.GetLogger(ctx).Info("healthmonitor: state unchanged, skipping commit", "down", currentDown)
			return
		}
		// Invoke callbacks as child workflows
		callbackType := entrypointTypeOnHealthAlert
		if !nextDown {
			callbackType = entrypointTypeOnHealthClear
		}
		callbacks, callbacksErr := m.getScopedCallbacks(ctx, callbackType, cfg.DependencyName, cfg.ClusterID)
		if callbacksErr != nil {
			workflow.GetLogger(ctx).Warn("healthmonitor: failed to load callbacks", "callbackType", callbackType, "error", callbacksErr)
		}
		for i, cb := range callbacks {
			id := fmt.Sprintf("healthmonitor-%s-%s-%s-%d", callbackType, cfg.ClusterID, cfg.DependencyName, i)
			child, childErr := m.executeEntrypointChild(ctx, cb, id, cb.Args())
			if childErr != nil {
				workflow.GetLogger(ctx).Warn("healthmonitor: callback start failed", "callbackType", callbackType, "callback", cb.Name(), "error", childErr)
				continue
			}
			if getErr := child.Future.Get(ctx, nil); getErr != nil {
				workflow.GetLogger(ctx).Warn("healthmonitor: callback failed", "callbackType", callbackType, "callback", cb.Name(), "error", getErr)
			}
		}
		currentDown = nextDown
		failures, successes = 0, 0
		workflow.GetLogger(ctx).Info("healthmonitor: state changed", "down", currentDown)
	}

	// Execute probe via child script workflow and query bool result
	probeID := fmt.Sprintf("healthmonitor-probe-%s-%s", cfg.ClusterID, cfg.DependencyName)
	child, err := m.executeEntrypointChild(ctx, entrypoint, probeID, entrypoint.Args())
	if err != nil {
		return fmt.Errorf("failed to start probe child workflow: %w", err)
	}

	if probeErr := child.Future.Get(ctx, nil); probeErr != nil {
		return fmt.Errorf("probe workflow failed: %w", probeErr)
	}

	qRes, err := m.queryWorkflowResult(ctx, child.WorkflowID, child.RunID, entrypoint.WorkflowName(), scriptrt.WorkFlowQueryName, true)
	if err != nil {
		return fmt.Errorf("failed to query probe result: %w", err)
	}

	healthy, ok := qRes.(bool)
	if !ok {
		return fmt.Errorf("probe returned non-bool result: %T", qRes)
	}

	workflow.GetLogger(ctx).Info("healthmonitor: probe result", "healthy", healthy, "failures", failures, "successes", successes, "currentDown", currentDown, "interval", cfg.Interval)

	// Record probe metrics
	metrics.Counter(metricHealthmonitorTotalProbes).Inc(1)
	if !healthy {
		metrics.Counter(metricHealthmonitorProbeFailures).Inc(1)
	}

	if healthy {
		successes++
		failures = 0
		if currentDown && successes >= cfg.UpThreshold {
			commit(false)
		}
	} else {
		failures++
		successes = 0
		if !currentDown && failures >= cfg.DownThreshold {
			commit(true)
		}
	}

	// Persist counters for deterministic testing and introspection
	if _, err := m.setDependencyStatusFn(ctx, setDependencyStatusArgs{
		DependencyName: cfg.DependencyName,
		ClusterID:      cfg.ClusterID,
		IsDown:         currentDown,
		Failures:       failures,
		Successes:      successes,
	}).Get(ctx); err != nil {
		return fmt.Errorf("failed to persist dependency status: %w", err)
	}

	return nil
}

func (m *Module) executeEntrypointChild(ctx workflow.Context, entrypoint *scriptrt.Entrypoint, id string, args map[string]any) (*core.ChildWorkflowResult, error) {
	req := core.WorkflowExecutionRequest{
		ScriptName:   entrypoint.ScriptName(),
		WorkflowName: entrypoint.WorkflowName(),
		WorkflowID:   id,
		TaskQueue:    m.w.TaskQueue(),
		Args:         args,
		Options:      []core.ExecuteWorkflowOption{core.WithSkipIndexing(true)},
	}
	return m.executeChildWorkflow(ctx, req)
}

// getScopedCallbacks returns latest callback entrypoints of the given type filtered by dependency/cluster.
func (m *Module) getScopedCallbacks(ctx workflow.Context, et scriptrt.EntrypointType, dependencyName, clusterID string) ([]*scriptrt.Entrypoint, error) {
	all, err := m.getEntrypoints(ctx, et)
	if err != nil {
		return nil, err
	}
	filtered := make([]*scriptrt.Entrypoint, 0, len(all))
	for _, ep := range all {
		opts, err := scriptrt.GetEntrypointOpt[healthCallbackSpecOpts](ep, "opts")
		if err != nil {
			continue
		}
		if opts.DependencyName == dependencyName && opts.ClusterID == clusterID {
			filtered = append(filtered, ep)
		}
	}
	return filtered, nil
}
