// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package truant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

const (
	HandleFactCheckResultsWorkflowName = "truant/handle_fact_check_results"
	HandleFactCheckResultsScheduleID   = "truant/handle_fact_check_results_schedule"

	// factCheckWorkflowTimeout caps a single run below the 10-minute cron interval so
	// a stalled run is server-terminated before the next tick fires, preventing the
	// schedule from being blocked on a stuck workflow.
	factCheckWorkflowTimeout = 9 * time.Minute

	// defaultDomainRedrainSuppressionWindow matches fact-checks' general_lookback so a
	// FACT domain drain is only counted once per lookback turnover.
	defaultDomainRedrainSuppressionWindow = 72 * time.Hour
)

// Module setup

type ModuleConfig struct {
	URL                          string                        `toml:"url"`
	FactCheckActionHandlerConfig *FactCheckActionHandlerConfig `toml:"fact_check"`
}

type FactCheckActionHandlerConfig struct {
	Enabled                        bool          `toml:"enabled"`                           // Whether to enable the fact check action handler
	ScheduleSpec                   string        `toml:"schedule_spec"`                     // The schedule spec for the fact check action handler
	FactCheckClusterID             string        `toml:"fact_check_cluster_id"`             // The cluster ID to get the latest results for. This corresponds to the cluster ID in the fact-checks config.
	ClusterID                      string        `toml:"cluster_id"`                        // The cluster ID as configured in the Slurm module
	MaxNodeActionsPerRun           int           `toml:"max_node_actions_per_run"`          // The maximum number of nodes to act on per run. Applies to both the inline and entrypoint paths; zero-value means zero dispatches.
	MaxDomainActionsPerRun         int           `toml:"max_domain_actions_per_run"`        // The maximum number of domains to act on per run. Applies to both the inline and entrypoint paths; zero-value means zero dispatches.
	DomainRedrainSuppressionWindow time.Duration `toml:"domain_redrain_suppression_window"` // A prior FACT-tagged drain on the action's hostname within this duration suppresses a new domain drain. Anchored to now; defaults to 72h (fact-checks general_lookback) so the rule only fires once per lookback turnover.
	ReservationIgnorePrefixes      []string      `toml:"reservation_ignore_prefixes"`       // Reservation name prefixes that protect individual node drain/reserve actions from fact-check. Nodes in reservations matching any prefix are skipped. Does not apply to domain drains.
	UseEntrypoints                 bool          `toml:"use_entrypoints"`                   // When true, drain actions route through registered on_fact_check_drain_node / on_fact_check_drain_domain Starlark entrypoints. When false, DrainNode is called inline via the nodeProvider. Flip to false in the deployment TOML to fall back to the old path without a code change.
	MaxResultAge                   time.Duration `toml:"max_result_age"`                    // Maximum acceptable age of the latest fact-check results. When the most recent run is older than this, the workflow no-ops instead of acting on stale data. Zero defaults to 1h.
}

func (config ModuleConfig) Validate() error {
	if config.URL == "" {
		return errors.New("Truant URL is required")
	}
	if config.FactCheckActionHandlerConfig != nil && config.FactCheckActionHandlerConfig.Enabled {
		if err := config.FactCheckActionHandlerConfig.Validate(); err != nil {
			return fmt.Errorf("failed to validate fact check action handler config: %w", err)
		}
	}
	return nil
}

func (config FactCheckActionHandlerConfig) Validate() error {
	if config.ScheduleSpec == "" {
		return errors.New("Schedule spec is required")
	}
	if config.FactCheckClusterID == "" {
		return errors.New("Fact checks cluster ID is required")
	}
	if config.ClusterID == "" {
		return errors.New("Cluster ID is required")
	}
	if config.MaxNodeActionsPerRun < 0 {
		return errors.New("Max node actions per run must be greater than or equal to 0")
	}
	if config.MaxDomainActionsPerRun < 0 {
		return errors.New("Max domain actions per run must be greater than or equal to 0")
	}
	if config.DomainRedrainSuppressionWindow < 0 {
		return errors.New("Domain redrain suppression window must be greater than or equal to 0")
	}
	if config.MaxResultAge < 0 {
		return errors.New("Max result age must be greater than or equal to 0")
	}
	for _, prefix := range config.ReservationIgnorePrefixes {
		if prefix == "" {
			return errors.New("reservation_ignore_prefixes must not contain empty strings")
		}
	}
	return nil
}

func (config *ModuleConfig) hydrateDefaults() {
	if config.FactCheckActionHandlerConfig == nil {
		config.FactCheckActionHandlerConfig = &FactCheckActionHandlerConfig{
			Enabled: false,
		}
	}
	if config.FactCheckActionHandlerConfig.Enabled {
		if config.FactCheckActionHandlerConfig.ScheduleSpec == "" {
			config.FactCheckActionHandlerConfig.ScheduleSpec = "*/10 * * * *"
		}
		if config.FactCheckActionHandlerConfig.DomainRedrainSuppressionWindow == 0 {
			config.FactCheckActionHandlerConfig.DomainRedrainSuppressionWindow = defaultDomainRedrainSuppressionWindow
		}
		if config.FactCheckActionHandlerConfig.MaxResultAge == 0 {
			config.FactCheckActionHandlerConfig.MaxResultAge = 1 * time.Hour
		}
	}
}

type Module struct {
	config                                   *ModuleConfig
	getLatestFactCheckResultsFn              temporalutil.ExecuteActivityFunc[getLatestFactCheckResultsArgs, FactCheckRun]
	getLatestFactCheckNodeResultFn           temporalutil.ExecuteActivityFunc[getLatestFactCheckNodeResultArgs, FactCheckRun]
	triggerOnFactCheckDrainNodeCallbacksFn   temporalutil.ExecuteActivityFunc[triggerOnFactCheckDrainNodeCallbacksArgs, triggerOnFactCheckDrainNodeCallbacksResult]
	triggerOnFactCheckDrainDomainCallbacksFn temporalutil.ExecuteActivityFunc[triggerOnFactCheckDrainDomainCallbacksArgs, triggerOnFactCheckDrainDomainCallbacksResult]
	nodeProvider                             NodeProvider
	metrics                                  *metrics.Module
	datacenter                               string
}

type NodeProvider interface {
	TopologyEnabled() bool
	GetTopology(ctx workflow.Context) (*topology.Topology, error)
	DrainNode(ctx workflow.Context, nodeID, reason string, waitForSync bool) error
	BulkDrain(ctx workflow.Context, nodeIDs []string, reason string, waitForSync bool) error
	AddNodeToReservation(ctx workflow.Context, nodeID, reservation string, waitForSync bool) error
	GetNodeReservationConflicts(ctx workflow.Context, nodeID, reservationName string) ([]string, error)
	GetRecentDrainEvents(ctx workflow.Context, nodeID string, start time.Time, end time.Time, limit int) ([]*slurm.DrainEvent, error)
	GetScontrolNode(ctx workflow.Context, waitForSync bool) (*noderegistry.DatacenterNode, error)
	NodeTimeZone(ctx workflow.Context, node *noderegistry.DatacenterNode) (*time.Location, error)
	GetRecentDrainEventsVia(ctx workflow.Context, node *noderegistry.DatacenterNode, timeZone *time.Location, nodeID string, start time.Time, end time.Time, limit int) ([]*slurm.DrainEvent, error)
	GetNodeByKey(ctx workflow.Context, nodeID string, waitForSync bool) (*slurm.Node, error)
}

// isNonNil returns true if the interface holds a non-nil value.
// A plain != nil check on an interface fails when it wraps a nil typed
// pointer (e.g. (*slurm.Module)(nil) passed as NodeProvider).
func isNonNil(v any) bool {
	return v != nil && !reflect.ValueOf(v).IsNil()
}

func NewModule(
	config *ModuleConfig,
	temporalWorker worker.Worker,
	s store.Store,
	taskQueue string,
	executeWorkflow func(context.Context, core.WorkflowExecutionRequest) (client.WorkflowRun, error),
	nodeProvider NodeProvider,
	metricsModule *metrics.Module,
	datacenter string,
) (*Module, error) {
	config.hydrateDefaults()
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("failed to validate module config: %w", err)
	}

	u, err := url.Parse(config.URL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse module config: %w", err)
	}

	httpClient := &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport)}
	ta := &truantActivities{
		url:             *u,
		httpClient:      httpClient,
		entrypoints:     s,
		taskQueue:       taskQueue,
		executeWorkflow: executeWorkflow,
	}

	mod := &Module{
		config:       config,
		nodeProvider: nodeProvider,
		metrics:      metricsModule,
		datacenter:   datacenter,
	}

	defineMetrics(mod)

	mod.getLatestFactCheckResultsFn = temporalutil.RegisterActivity(temporalWorker, "truant", "get_latest_fact_check_results", ta.GetLatestFactCheckResults, temporalutil.DefaultFastTimeout)
	mod.getLatestFactCheckNodeResultFn = temporalutil.RegisterActivity(temporalWorker, "truant", "get_latest_fact_check_node_result", ta.GetLatestFactCheckNodeResult, temporalutil.DefaultFastTimeout)
	mod.triggerOnFactCheckDrainNodeCallbacksFn = temporalutil.RegisterActivity(temporalWorker, "truant", "trigger_on_fact_check_drain_node_callbacks", ta.triggerOnFactCheckDrainNodeCallbacks, temporalutil.Timeout{
		StartToClose:    10 * time.Minute,
		ScheduleToClose: 30 * time.Minute,
	})
	mod.triggerOnFactCheckDrainDomainCallbacksFn = temporalutil.RegisterActivity(temporalWorker, "truant", "trigger_on_fact_check_drain_domain_callbacks", ta.triggerOnFactCheckDrainDomainCallbacks, temporalutil.Timeout{
		StartToClose:    10 * time.Minute,
		ScheduleToClose: 30 * time.Minute,
	})

	if config.FactCheckActionHandlerConfig.Enabled && !isNonNil(mod.nodeProvider) {
		return nil, fmt.Errorf("node provider is required when fact check action handler is enabled")
	}
	if config.FactCheckActionHandlerConfig.Enabled && isNonNil(mod.nodeProvider) && !mod.nodeProvider.TopologyEnabled() {
		return nil, fmt.Errorf("slurm topology must be enabled when fact check is enabled (set topology_enabled = true in slurm config)")
	}

	// Schedule created by moduleloader via ScheduleSpecs.
	temporalWorker.RegisterWorkflow(HandleFactCheckResultsWorkflowName, mod.handleFactCheckResultsWorkflow)

	return mod, nil
}

func (m *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	if !m.config.FactCheckActionHandlerConfig.Enabled {
		return nil
	}
	return []client.ScheduleOptions{{
		ID: HandleFactCheckResultsScheduleID,
		Spec: client.ScheduleSpec{
			CronExpressions: []string{m.config.FactCheckActionHandlerConfig.ScheduleSpec},
		},
		Action: &client.ScheduleWorkflowAction{
			ID:                       HandleFactCheckResultsScheduleID,
			Workflow:                 HandleFactCheckResultsWorkflowName,
			TaskQueue:                taskQueue,
			WorkflowExecutionTimeout: factCheckWorkflowTimeout,
		},
	}}
}

// Module workflow functions

func (m *Module) handleFactCheckResultsWorkflow(ctx workflow.Context) (*FactCheckActionHandlerResult, error) {
	since := workflow.Now(ctx).Add(-m.config.FactCheckActionHandlerConfig.MaxResultAge)
	results, err := m.getLatestFactCheckResultsFn(ctx, getLatestFactCheckResultsArgs{
		ClusterID: m.config.FactCheckActionHandlerConfig.FactCheckClusterID,
		Since:     since,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get latest fact check results: %w", err)
	}
	if results == nil {
		// Truant returns 404 (collapsed to a nil run by the activity) when no
		// fact-check run lands within MaxResultAge. Skip the action handler so
		// we don't act on stale data; the producer cron's own completion-time
		// alert surfaces the upstream outage. Record metrics so the freshness
		// signal (MetricFactCheckWorkflowRunsTotal) still advances on every
		// successful tick — see metrics.go.
		workflow.GetLogger(ctx).Info("no fresh fact check results; skipping action handler")
		result := &FactCheckActionHandlerResult{}
		m.recordFactCheckMetrics(ctx, result)
		return result, nil
	}
	handler := NewFactCheckActionHandler(*results, m.nodeProvider, &HandlerConfig{
		ClusterID:                      m.config.FactCheckActionHandlerConfig.ClusterID,
		MaxNodeActionsPerRun:           m.config.FactCheckActionHandlerConfig.MaxNodeActionsPerRun,
		MaxDomainActionsPerRun:         m.config.FactCheckActionHandlerConfig.MaxDomainActionsPerRun,
		DomainRedrainSuppressionWindow: m.config.FactCheckActionHandlerConfig.DomainRedrainSuppressionWindow,
		ReservationIgnorePrefixes:      m.config.FactCheckActionHandlerConfig.ReservationIgnorePrefixes,
		UseEntrypoints:                 m.config.FactCheckActionHandlerConfig.UseEntrypoints,
		TriggerNodeCallback: func(ctx workflow.Context, node *slurm.Node, drainReason string) error {
			_, triggerErr := m.triggerOnFactCheckDrainNodeCallbacksFn(ctx, triggerOnFactCheckDrainNodeCallbacksArgs{
				Node:        node,
				DrainReason: drainReason,
			}).Get(ctx)
			return triggerErr
		},
		TriggerDomainCallback: func(ctx workflow.Context, clusterID, nodePattern string, nodes []string, drainReason string) error {
			_, triggerErr := m.triggerOnFactCheckDrainDomainCallbacksFn(ctx, triggerOnFactCheckDrainDomainCallbacksArgs{
				ClusterID:   clusterID,
				NodePattern: nodePattern,
				Nodes:       nodes,
				DrainReason: drainReason,
			}).Get(ctx)
			return triggerErr
		},
	})
	result, err := handler.Execute(ctx)
	if err != nil {
		return result, err
	}

	// Record metrics for result dimensions
	m.recordFactCheckMetrics(ctx, result)

	workflow.GetLogger(ctx).Info("fact check workflow summary",
		"nodes_drained", len(result.NodesDrained),
		"domains_drained", len(result.DomainsDrained),
		"nodes_reserved", len(result.NodesReserved),
		"all_nodes_actioned", len(result.AllNodesActioned),
		"nodes_drained_list", result.NodesDrained,
		"domains_drained_list", result.DomainsDrained,
		"nodes_reserved_list", result.NodesReserved,
	)

	return result, nil
}

// Starlark setup functions

func (m *Module) Doc() string {
	return "This module provides integration with Truant, the health check service."
}

func (m *Module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("This struct represents a fact check run.", &FactCheckRun{}),
		scriptrt.MakeStarType("This struct represents a fact check result.", &FactCheckResult{}),
	}
}

func (m *Module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"get_latest_fact_check_results": scriptrt.MakeStarFn(
			"Get the latest fact check results from Truant. Intended for introspection of Truant; try not to use in automated scripts.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "The cluster ID to get the latest results for.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{
				{Name: "run", Doc: "The fact check run."},
			},
			func(t *starlark.Thread, clusterID string) (*FactCheckRun, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, fmt.Errorf("cannot call truant.get_latest_fact_check_results from outside temporal workflow")
				}
				if clusterID == "" {
					clusterID = scriptrt.ClusterID(t)
				}
				return m.getLatestFactCheckResultsFn(ctx, getLatestFactCheckResultsArgs{ClusterID: clusterID}).Get(ctx)
			},
		),
		"get_latest_fact_check_node_result": scriptrt.MakeStarFn(
			"Get the latest fact check result for a single node from Truant. Node-scoped: unaffected by newer cluster-wide runs, so prefer this over get_latest_fact_check_results in automated scripts. Returns the run containing this node's result, or None.",
			[]scriptrt.Param{
				{Name: "hostname", Doc: "The hostname of the node to get the latest result for."},
				{Name: "cluster_id", Doc: "The cluster ID; resolved internally when empty.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{
				{Name: "run", Doc: "The fact check run containing the node's result."},
			},
			func(t *starlark.Thread, hostname string, clusterID string) (*FactCheckRun, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, fmt.Errorf("cannot call truant.get_latest_fact_check_node_result from outside temporal workflow")
				}
				if clusterID == "" {
					clusterID = scriptrt.ClusterID(t)
				}
				return m.getLatestFactCheckNodeResultFn(ctx, getLatestFactCheckNodeResultArgs{ClusterID: clusterID, Hostname: hostname}).Get(ctx)
			},
		),
		"on_fact_check_drain_node": scriptrt.MakeStarFn(
			"Register a callback workflow launched when the truant fact-check action handler decides to drain a node.",
			[]scriptrt.Param{
				{Name: "callback_name", Doc: "The name of the callback to register."},
				{Name: "workflow", Doc: "The workflow to launch for each flagged node."},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, callbackName string, wf *workflows.Workflow) error {
				if _, ok := scriptrt.TemporalWorkflowContextFromThread(t); ok {
					return fmt.Errorf("cannot call on_fact_check_drain_node from a temporal workflow")
				}
				return core.RegisterEntrypoint(s, wf.Spec, callbackName, scriptrt.EntrypointTypeOnFactCheckDrainNode, nil, nil)
			},
			scriptrt.AllowDuringValidation(),
		),
		"on_fact_check_drain_domain": scriptrt.MakeStarFn(
			"Register a callback workflow launched when the truant fact-check action handler decides to drain a block (domain).",
			[]scriptrt.Param{
				{Name: "callback_name", Doc: "The name of the callback to register."},
				{Name: "workflow", Doc: "The workflow to launch for each flagged block."},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, callbackName string, wf *workflows.Workflow) error {
				if _, ok := scriptrt.TemporalWorkflowContextFromThread(t); ok {
					return fmt.Errorf("cannot call on_fact_check_drain_domain from a temporal workflow")
				}
				return core.RegisterEntrypoint(s, wf.Spec, callbackName, scriptrt.EntrypointTypeOnFactCheckDrainDomain, nil, nil)
			},
			scriptrt.AllowDuringValidation(),
		),
		"is_fact_check_service_healthy": scriptrt.MakeStarFn(
			"Returns True if the fact-check service has posted fresh results within the given window. Uses fact_check_cluster_id from the truant module config so callers don't need to know it. Returns False if no results have ever been posted or if the most recent result is older than max_age_seconds.",
			[]scriptrt.Param{
				{Name: "max_age_seconds", Doc: "Maximum acceptable age of the most recent fact-check result in seconds. Defaults to 3600 (1 hour).", Optional: true, Default: 3600},
			},
			[]scriptrt.Return{
				{Name: "healthy", Doc: "True if results are fresh, False if stale or missing."},
			},
			func(ctx workflow.Context, maxAgeSeconds int) (bool, error) {
				clusterID := m.config.FactCheckActionHandlerConfig.FactCheckClusterID
				if clusterID == "" {
					return false, fmt.Errorf("fact_check_cluster_id is not configured for the truant module; cannot probe fact-check service health")
				}
				run, err := m.getLatestFactCheckResultsFn(ctx, getLatestFactCheckResultsArgs{ClusterID: clusterID}).Get(ctx)
				if err != nil {
					return false, fmt.Errorf("failed to query truant: %w", err)
				}
				if run == nil {
					return false, nil
				}
				age := workflow.Now(ctx).Sub(run.CompletedAt)
				return age <= time.Duration(maxAgeSeconds)*time.Second, nil
			},
		),
	}
}

type FactCheckRun struct {
	CompletedAt time.Time         `json:"completed_at"`
	Results     []FactCheckResult `json:"results"`
}

func (f FactCheckRun) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"completed_at": scriptrt.MakeStarValue("The time the fact check run completed.", f.CompletedAt),
		"results":      scriptrt.MakeStarValue("The results of the fact check run.", f.Results),
	}
}

type FactCheckResult struct {
	Hostname      string    `json:"hostname"`
	Action        string    `json:"action"`
	Suggestion    string    `json:"suggestion"`
	DrainReason   string    `json:"drain_reason"`
	Reservation   string    `json:"reservation"`
	LastFailureAt time.Time `json:"last_failure_at"`
	Peer          string    `json:"peer"`
}

func (f FactCheckResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"hostname":        scriptrt.MakeStarValue("The hostname of the fact check result.", f.Hostname),
		"action":          scriptrt.MakeStarValue("The action of the fact check result.", f.Action),
		"suggestion":      scriptrt.MakeStarValue("The suggestion of the fact check result.", f.Suggestion),
		"drain_reason":    scriptrt.MakeStarValue("The drain reason of the fact check result.", f.DrainReason),
		"reservation":     scriptrt.MakeStarValue("The reservation of the fact check result.", f.Reservation),
		"last_failure_at": scriptrt.MakeStarValue("The time the fact check result last failed.", f.LastFailureAt),
		"peer":            scriptrt.MakeStarValue("The bad-pair peer hostname this node is paired with (IB-12 results only).", f.Peer),
	}
}
