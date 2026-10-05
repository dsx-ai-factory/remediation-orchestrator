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
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

// MaterializedViewManagerConfig defines a materialized view that should be automatically refreshed.
// The materialized view itself should be created via SQL migrations.
type MaterializedViewManagerConfig struct {
	// Name is the name of the materialized view (e.g., "agent_tool_path_stats")
	Name string `json:"name"`

	// RefreshInterval is how often the materialized view should be refreshed.
	RefreshInterval time.Duration `json:"refresh_interval"`

	// HasUniqueIndex indicates whether the materialized view has a unique index.
	// When true, REFRESH MATERIALIZED VIEW CONCURRENTLY is used, which allows
	// reads during refresh but requires a unique index on the view.
	// When false, a regular REFRESH is used which blocks reads during refresh.
	HasUniqueIndex bool `json:"has_unique_index"`
}

// MaterializedViewProvider declares materialized views that should be refreshed
// on a schedule. Static loading registers declarations immediately; dynamic
// loading registers them through module reconciliation.
type MaterializedViewProvider interface {
	MaterializedViewManagerConfigs() []MaterializedViewManagerConfig
}

// Validate checks if the configuration is valid.
func (c *MaterializedViewManagerConfig) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("materialized view name is required")
	}
	if c.RefreshInterval <= 0 {
		return fmt.Errorf("refresh interval must be positive for materialized view %q", c.Name)
	}
	if c.RefreshInterval < time.Minute {
		return fmt.Errorf("refresh interval must be at least 1 minute for materialized view %q", c.Name)
	}
	return nil
}

// MaterializedViewManager handles the scheduled refresh of materialized views.
// The materialized views themselves should be created via SQL migrations.
type MaterializedViewManager struct {
	pool                            *pgxpool.Pool
	client                          client.Client
	worker                          worker.Worker
	logger                          *slog.Logger
	configs                         map[string]MaterializedViewManagerConfig // viewName -> config
	refreshMaterializedViewActivity temporalutil.ExecuteActivityFunc[refreshMaterializedViewArgs, struct{}]
}

type refreshMaterializedViewArgs struct {
	ViewName       string `json:"view_name"`
	HasUniqueIndex *bool  `json:"has_unique_index,omitempty"`
}

// refreshMaterializedViewWorkflowName is the workflow name for refreshing materialized views.
const refreshMaterializedViewWorkflowName = "refresh-materialized-view"

// NewMaterializedViewManager creates a new manager for materialized views.
func NewMaterializedViewManager(
	pool *pgxpool.Pool,
	c client.Client,
	w worker.Worker,
	logger *slog.Logger,
) *MaterializedViewManager {
	m := &MaterializedViewManager{
		pool:    pool,
		client:  c,
		worker:  w,
		logger:  logger,
		configs: make(map[string]MaterializedViewManagerConfig),
	}

	// Register the refresh activity and workflow
	m.refreshMaterializedViewActivity = temporalutil.RegisterActivity(
		w, "core", "refresh_materialized_view",
		m.refreshMaterializedView, temporalutil.DefaultSlowTimeout,
	)
	w.RegisterWorkflow(refreshMaterializedViewWorkflowName, m.refreshMaterializedViewWorkflow)

	return m
}

// Register adds a materialized view to be refreshed on a schedule.
// The materialized view must already exist (created via SQL migrations).
func (m *MaterializedViewManager) Register(ctx context.Context, config MaterializedViewManagerConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}

	// Store the config for direct refreshes and legacy scheduled inputs.
	m.configs[config.Name] = config

	// Create the schedule for this view
	if err := m.createRefreshSchedule(ctx, config); err != nil {
		return fmt.Errorf("failed to create refresh schedule for %q: %w", config.Name, err)
	}

	m.logger.Info("Registered materialized view for refresh",
		"name", config.Name,
		"refresh_interval", config.RefreshInterval,
		"has_unique_index", config.HasUniqueIndex)

	return nil
}

// EnsureRefreshSchedule creates or updates a materialized view's refresh
// schedule without retaining process-local refresh state.
func (m *MaterializedViewManager) EnsureRefreshSchedule(ctx context.Context, config MaterializedViewManagerConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if err := m.createRefreshSchedule(ctx, config); err != nil {
		return fmt.Errorf("failed to create refresh schedule for %q: %w", config.Name, err)
	}
	return nil
}

// createRefreshSchedule creates a Temporal schedule to periodically refresh the materialized view.
func (m *MaterializedViewManager) createRefreshSchedule(ctx context.Context, config MaterializedViewManagerConfig) error {
	scheduleID := fmt.Sprintf("%s-%s", refreshMaterializedViewWorkflowName, config.Name)
	workflowID := fmt.Sprintf("%s-%s-run", refreshMaterializedViewWorkflowName, config.Name)
	hasUniqueIndex := config.HasUniqueIndex

	return workflowexec.Global().CreateOrUpdateSchedule(ctx, m.client, workflowexec.GlobalScheduleRequest{
		ID:       scheduleID,
		ActionID: workflowID,
		Options: client.ScheduleOptions{
			Spec: client.ScheduleSpec{
				Intervals: []client.ScheduleIntervalSpec{
					{Every: config.RefreshInterval},
				},
				Jitter: time.Minute,
			},
			Action: &client.ScheduleWorkflowAction{
				Workflow:  refreshMaterializedViewWorkflowName,
				TaskQueue: m.worker.TaskQueue(),
				Args: []any{refreshMaterializedViewArgs{
					ViewName:       config.Name,
					HasUniqueIndex: &hasUniqueIndex,
				}},
			},
		},
	})
}

// refreshMaterializedViewWorkflow is the workflow that refreshes a materialized view.
func (m *MaterializedViewManager) refreshMaterializedViewWorkflow(ctx workflow.Context, args refreshMaterializedViewArgs) error {
	_, err := m.refreshMaterializedViewActivity(ctx, args).Get(ctx)
	return err
}

// refreshMaterializedView is the activity that refreshes a materialized view.
func (m *MaterializedViewManager) refreshMaterializedView(ctx context.Context, args refreshMaterializedViewArgs) (*struct{}, error) {
	var err error
	if args.HasUniqueIndex == nil {
		err = m.Refresh(ctx, args.ViewName)
	} else {
		err = m.refresh(ctx, args.ViewName, *args.HasUniqueIndex)
	}
	if err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}

// Refresh immediately refreshes a materialized view by name.
// If the view was registered with HasUniqueIndex=true, uses CONCURRENTLY once
// the view has been populated. Unpopulated views must be refreshed normally for
// their initial populate.
func (m *MaterializedViewManager) Refresh(ctx context.Context, viewName string) error {
	// Check if this view is registered and has a unique index.
	config, registered := m.configs[viewName]
	return m.refresh(ctx, viewName, registered && config.HasUniqueIndex)
}

func (m *MaterializedViewManager) refresh(ctx context.Context, viewName string, hasUniqueIndex bool) error {
	if m.pool == nil {
		return fmt.Errorf("database pool not configured")
	}

	useConcurrently := false
	if hasUniqueIndex {
		populated, err := m.isMaterializedViewPopulated(ctx, viewName)
		if err != nil {
			return fmt.Errorf("failed to determine populated state for materialized view %q: %w", viewName, err)
		}
		useConcurrently = populated
	}

	var query string
	if useConcurrently {
		query = fmt.Sprintf("REFRESH MATERIALIZED VIEW CONCURRENTLY %s", viewName)
	} else {
		query = fmt.Sprintf("REFRESH MATERIALIZED VIEW %s", viewName)
	}

	if _, err := m.pool.Exec(ctx, query); err != nil {
		return fmt.Errorf("failed to refresh materialized view %q: %w", viewName, err)
	}

	m.logger.Info("Refreshed materialized view", "name", viewName, "concurrent", useConcurrently)
	return nil
}

func (m *MaterializedViewManager) isMaterializedViewPopulated(ctx context.Context, viewName string) (bool, error) {
	var populated bool
	err := m.pool.QueryRow(ctx, `
		SELECT c.relispopulated
		FROM pg_catalog.pg_class c
		WHERE c.oid = pg_catalog.to_regclass($1)
		  AND c.relkind = 'm'
	`, viewName).Scan(&populated)
	if err != nil {
		return false, err
	}
	return populated, nil
}

// RefreshAll refreshes multiple materialized views in parallel.
// Returns an error if any refresh fails.
func (m *MaterializedViewManager) RefreshAll(ctx context.Context, viewNames ...string) error {
	if len(viewNames) == 0 {
		return nil
	}

	errChan := make(chan error, len(viewNames))
	for _, name := range viewNames {
		go func(viewName string) {
			errChan <- m.Refresh(ctx, viewName)
		}(name)
	}

	var errs []error
	for range viewNames {
		if err := <-errChan; err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}
