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
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

//go:embed templates/*
var templateFS embed.FS

type healthMonitorUI struct {
	store             store.Store
	logger            *slog.Logger
	temporalUIBaseURL string
	tenantExecutor    *workflowexec.TenantExecutor
	scheduleTenant    identity.TenantIdentity
}

func (m *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	ui := &healthMonitorUI{
		store:             m.store,
		logger:            m.logger,
		temporalUIBaseURL: m.temporalUIBaseURL,
		tenantExecutor:    m.tenantWorkflowExecutor,
		scheduleTenant:    m.scheduleTenant,
	}
	mux.HandleFunc("GET /debug/healthmonitor", rbac.ScopeNodeView, ui.handleDependencyHealthPage)
}

func (ui *healthMonitorUI) handleDependencyHealthPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	table, err := ui.createDependencyHealthTable(ctx)
	if err != nil {
		ui.logger.Error("could not create dependency health table", slog.Any("error", err))
		http.Error(w, "Failed to create dependency health table", http.StatusInternalServerError)
		return
	}

	healthRecords, err := ui.store.ListDependencyHealth(ctx)
	if err != nil {
		ui.logger.Error("could not get dependency health records", slog.Any("error", err))
		http.Error(w, "Failed to get dependency health records", http.StatusInternalServerError)
		return
	}

	var healthyCount, unhealthyCount int
	for _, record := range healthRecords {
		if record.IsDown {
			unhealthyCount++
		} else {
			healthyCount++
		}
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/dependency_health.html", htmlutil.MapPage{
			"Table":          tableHTML,
			"Title":          "Dependency Health Monitor",
			"TotalRecords":   len(healthRecords),
			"HealthyCount":   healthyCount,
			"UnhealthyCount": unhealthyCount,
			"LastUpdated":    time.Now(),
		})
	}

	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

type dependencyHealthTableProvider struct {
	store             store.Store
	temporalUIBaseURL string
	tenantExecutor    *workflowexec.TenantExecutor
	scheduleTenant    identity.TenantIdentity
}

type recentRun struct {
	StartTime   time.Time
	TemporalURL string
}

type dependencyHealthRow struct {
	DependencyName       string
	ClusterID            string
	IsDown               bool
	ConsecutiveFailures  int
	ConsecutiveSuccesses int
	LastChangedAt        time.Time
	Interval             *time.Duration
	DownThreshold        *int
	UpThreshold          *int
	RecentRuns           []recentRun
}

func (p *dependencyHealthTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	records, err := p.store.ListDependencyHealth(ctx)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get dependency health: %w", err)
	}

	configMap := make(map[string]*monitorEntrypointConfig)
	entrypoints, err := p.store.GetLatestEntrypoints(ctx, monitorEntrypointType)
	if err == nil {
		for _, ep := range entrypoints {
			cfg, err := scriptrt.GetEntrypointOpt[monitorEntrypointConfig](ep, monitorEntrypointOptsKey)
			if err == nil && cfg != nil {
				key := cfg.DependencyName + ":" + cfg.ClusterID
				configMap[key] = cfg
			}
		}
	}

	tableRows := make([]any, len(records))
	for i, record := range records {
		row := dependencyHealthRow{
			DependencyName:       record.DependencyName,
			ClusterID:            record.ClusterID,
			IsDown:               record.IsDown,
			ConsecutiveFailures:  record.ConsecutiveFailures,
			ConsecutiveSuccesses: record.ConsecutiveSuccesses,
			LastChangedAt:        record.LastChangedAt,
		}

		key := record.DependencyName + ":" + record.ClusterID
		if cfg, ok := configMap[key]; ok {
			row.Interval = &cfg.Interval
			row.DownThreshold = &cfg.DownThreshold
			row.UpThreshold = &cfg.UpThreshold
		}

		row.RecentRuns = p.getRecentRuns(ctx, record.ClusterID, record.DependencyName)

		// Use map with whole row for formatters that need multiple fields
		tableRows[i] = map[string]any{
			"dependency_name": row.DependencyName,
			"cluster_id":      row.ClusterID,
			"status":          row,
			"config":          row,
			"progress":        row,
			"recent_runs":     row,
			"last_changed_at": row,
		}
	}

	return htmlutil.TableData{
		TotalItems: len(records),
		Rows:       tableRows,
	}, nil
}

func (p *dependencyHealthTableProvider) getRecentRuns(ctx context.Context, clusterID, dependencyName string) []recentRun {
	scheduleID, err := p.resolveScheduleID(clusterID, dependencyName)
	if err != nil {
		return nil
	}
	handle := temporalutil.ClientFromContext(ctx).ScheduleClient().GetHandle(ctx, scheduleID)

	desc, err := handle.Describe(ctx)
	if err != nil {
		return nil
	}

	var runs []recentRun
	if desc.Info.RecentActions == nil {
		return runs
	}

	maxRuns := 5
	for i, action := range desc.Info.RecentActions {
		if i >= maxRuns {
			break
		}

		if action.StartWorkflowResult == nil {
			continue
		}

		workflowID := action.StartWorkflowResult.WorkflowID
		run := recentRun{
			StartTime: action.ActualTime,
		}

		runID := p.getWorkflowRunID(ctx, workflowID)
		if runID != "" && p.temporalUIBaseURL != "" {
			run.TemporalURL = fmt.Sprintf("%sworkflows/%s/%s",
				p.temporalUIBaseURL,
				url.PathEscape(workflowID),
				url.PathEscape(runID))
		}

		runs = append(runs, run)
	}

	return runs
}

func (p *dependencyHealthTableProvider) resolveScheduleID(clusterID, dependencyName string) (string, error) {
	logicalID := fmt.Sprintf("healthmonitor_%s_%s_schedule", clusterID, dependencyName)
	return p.tenantExecutor.ResolveID(contextForTenant(p.scheduleTenant), workflowexec.LogicalID(logicalID))
}

func (p *dependencyHealthTableProvider) getWorkflowRunID(ctx context.Context, workflowID string) string {
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	desc, err := temporalutil.ClientFromContext(queryCtx).DescribeWorkflowExecution(queryCtx, workflowID, "")
	if err != nil {
		return ""
	}

	return desc.WorkflowExecutionInfo.Execution.RunId
}

func (ui *healthMonitorUI) createDependencyHealthTable(ctx context.Context) (*htmlutil.Table, error) {
	columns := []htmlutil.Column{
		{
			ID:       "dependency_name",
			Header:   "Dependency",
			Field:    "dependency_name",
			Sortable: false,
			Width:    "12%",
		},
		{
			ID:       "cluster_id",
			Header:   "Cluster",
			Field:    "cluster_id",
			Sortable: false,
		},
		{
			ID:       "status",
			Header:   "Status",
			Field:    "status",
			Sortable: false,
			Width:    "100px",
		},
		{
			ID:       "config",
			Header:   "Config",
			Field:    "config",
			Sortable: false,
			Width:    "14%",
		},
		{
			ID:       "progress",
			Header:   "Progress",
			Field:    "progress",
			Sortable: false,
			Width:    "14%",
		},
		{
			ID:       "recent_runs",
			Header:   "Recent Runs",
			Field:    "recent_runs",
			Sortable: false,
			Width:    "28%",
		},
		{
			ID:       "last_changed_at",
			Header:   "Last Changed",
			Field:    "last_changed_at",
			Sortable: false,
			Width:    htmlutil.TimestampColumnWidth,
		},
	}

	provider := &dependencyHealthTableProvider{
		store:             ui.store,
		temporalUIBaseURL: htmlutil.AuthorizedTemporalUIBaseURL(ctx),
		tenantExecutor:    ui.tenantExecutor,
		scheduleTenant:    ui.scheduleTenant,
	}

	statusFormatter := func(value any) template.HTML {
		row, ok := value.(dependencyHealthRow)
		if !ok {
			return template.HTML("")
		}
		if row.IsDown {
			return template.HTML(`<nve-badge status="danger">DOWN</nve-badge>`)
		}
		return template.HTML(`<nve-badge status="success">UP</nve-badge>`)
	}

	configFormatter := func(value any) template.HTML {
		row, ok := value.(dependencyHealthRow)
		if !ok {
			return template.HTML("")
		}
		if row.Interval == nil || row.DownThreshold == nil || row.UpThreshold == nil {
			return template.HTML("")
		}
		return template.HTML(fmt.Sprintf(`<div class="text-sm text-gray-900 dark:text-gray-100">
			<div class="font-medium">Interval: %s</div>
			<div class="text-xs text-gray-500 dark:text-gray-400">Down after: %d failures</div>
			<div class="text-xs text-gray-500 dark:text-gray-400">Up after: %d successes</div>
		</div>`, row.Interval, *row.DownThreshold, *row.UpThreshold))
	}

	progressFormatter := func(value any) template.HTML {
		row, ok := value.(dependencyHealthRow)
		if !ok {
			return template.HTML("")
		}

		if row.IsDown {
			// Show progress toward recovery
			threshold := "?"
			if row.UpThreshold != nil {
				threshold = fmt.Sprintf("%d", *row.UpThreshold)
			}
			return template.HTML(fmt.Sprintf(`<div class="text-sm">
				<div class="text-green-600 dark:text-green-400">Recovery: %d / %s successes</div>
			</div>`, row.ConsecutiveSuccesses, threshold))
		}
		// Show progress toward tripping
		threshold := "?"
		if row.DownThreshold != nil {
			threshold = fmt.Sprintf("%d", *row.DownThreshold)
		}
		return template.HTML(fmt.Sprintf(`<div class="text-sm">
			<div class="text-red-600 dark:text-red-400">Failures: %d / %s</div>
		</div>`, row.ConsecutiveFailures, threshold))
	}

	const recentRunsTooltipID = "healthmonitor-recent-runs-tooltip"
	recentRunsFormatter := func(value any) template.HTML {
		row, ok := value.(dependencyHealthRow)
		if !ok || len(row.RecentRuns) == 0 {
			return template.HTML("")
		}

		var html string
		html += `<div class="flex flex-wrap gap-1">`
		for _, run := range row.RecentRuns {
			if run.TemporalURL != "" {
				tooltipText := fmt.Sprintf("%s — Click to open in Temporal", run.StartTime.Format("15:04:05"))
				html += fmt.Sprintf(`<a href="%s" target="_blank" style="text-decoration: none;"><nve-badge color="purple-violet" style="cursor: pointer;" interestfor="%s" data-tooltip-content="%s">%s</nve-badge></a>`,
					run.TemporalURL, recentRunsTooltipID, tooltipText, run.StartTime.Format("15:04"))
			} else {
				tooltipText := run.StartTime.Format("15:04:05")
				html += fmt.Sprintf(`<nve-badge color="purple-violet" interestfor="%s" data-tooltip-content="%s">%s</nve-badge>`,
					recentRunsTooltipID, tooltipText, run.StartTime.Format("15:04"))
			}
		}
		html += `</div>`
		return template.HTML(html)
	}

	timestampFormatter := func(value any) template.HTML {
		row, ok := value.(dependencyHealthRow)
		if !ok {
			return template.HTML("")
		}
		return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"/>`, row.LastChangedAt.Format(time.RFC3339Nano)))
	}

	table, err := htmlutil.NewTable(htmlutil.TableOptions{
		ID:        "dependency-health-table",
		BasePath:  "/debug/healthmonitor",
		Columns:   columns,
		PageSizes: []int{25, 50, 100},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"status":          statusFormatter,
			"config":          configFormatter,
			"progress":        progressFormatter,
			"recent_runs":     recentRunsFormatter,
			"last_changed_at": timestampFormatter,
		},
	}, provider)
	if err != nil {
		return nil, fmt.Errorf("failed to create table: %w", err)
	}

	return table, nil
}
