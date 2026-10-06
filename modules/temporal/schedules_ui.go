// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporal

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type scheduleRunInfo struct {
	WorkflowID  string
	Status      string
	StartTime   time.Time
	Duration    time.Duration
	TemporalURL string
}

type scheduleForUI struct {
	ID              string
	FullID          string
	WorkflowName    string
	Status          string
	CronExpressions []string
	Intervals       []string
	RecentRuns      []scheduleRunInfo
	IsPaused        bool
	TemporalURL     string
}

func (tui *temporalUI) schedulesListHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	temporalUIBaseURL := htmlutil.AuthorizedTemporalUIBaseURL(ctx)
	provider, err := tui.newSchedulesTableProvider(ctx, temporalUIBaseURL)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to list schedules: %v", err), http.StatusInternalServerError)
		return
	}

	table, err := provider.createSchedulesTable()
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create schedules table: %v", err), http.StatusInternalServerError)
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/schedules_list.html", htmlutil.MapPage{
			"Table":              tableHTML,
			"Title":              "Temporal Schedules",
			"TotalSchedules":     len(provider.schedules),
			"LastUpdated":        time.Now(),
			"TemporalUIBasePath": temporalUIBaseURL,
		})
	}

	// Use the table's handler
	handler := table.CreateHandler(pageRenderer)
	handler(w, r)
}

// schedulesTableProvider implements htmlutil.DataProvider to render the
// already-fetched schedule data.
type schedulesTableProvider struct {
	schedules         []scheduleForUI
	temporalUIBaseURL string
}

// newSchedulesTableProvider immediately fetches all the schedules once, then
// returns a table provider that can render those results.
//
// This pattern lets us populate the total count and filter type dropdowns on
// the table without performing multiple fetches.
func (tui *temporalUI) newSchedulesTableProvider(ctx context.Context, temporalUIBaseURL string) (*schedulesTableProvider, error) {
	schedules, err := fetchAllSchedules(ctx, temporalUIBaseURL)
	if err != nil {
		return nil, err
	}
	return &schedulesTableProvider{
		schedules:         schedules,
		temporalUIBaseURL: temporalUIBaseURL,
	}, nil
}

func (p *schedulesTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	// Apply filters
	filteredSchedules := make([]scheduleForUI, 0, len(p.schedules))
	for _, s := range p.schedules {
		// Filter by schedule name
		if nameFilter := req.Filters["schedule_id"]; nameFilter != "" {
			if !strings.Contains(strings.ToLower(s.ID), strings.ToLower(nameFilter)) {
				continue
			}
		}

		// Filter by status
		if statusFilter := req.Filters["status"]; statusFilter != "" {
			if s.Status != statusFilter {
				continue
			}
		}

		// Filter by workflow name
		if workflowFilter := req.Filters["workflow_name"]; workflowFilter != "" {
			if s.WorkflowName != workflowFilter {
				continue
			}
		}

		// Filter by workflow name text search
		if workflowTextFilter := req.Filters["workflow_name_text"]; workflowTextFilter != "" {
			if !strings.Contains(strings.ToLower(s.WorkflowName), strings.ToLower(workflowTextFilter)) {
				continue
			}
		}

		filteredSchedules = append(filteredSchedules, s)
	}

	// Apply sorting
	if req.SortColumn != "" {
		sort.Slice(filteredSchedules, func(i, j int) bool {
			var less bool
			switch req.SortColumn {
			case "schedule_id":
				less = filteredSchedules[i].ID < filteredSchedules[j].ID
			case "workflow_name":
				less = filteredSchedules[i].WorkflowName < filteredSchedules[j].WorkflowName
			case "status":
				less = filteredSchedules[i].Status < filteredSchedules[j].Status
			default:
				less = filteredSchedules[i].ID < filteredSchedules[j].ID
			}
			if req.SortDir == htmlutil.SortDesc {
				return !less
			}
			return less
		})
	}

	// Paginate
	totalItems := len(filteredSchedules)
	start := min((req.Page-1)*req.PageSize, totalItems)
	end := min(start+req.PageSize, totalItems)
	pageSchedules := filteredSchedules[start:end]

	// Only populate recent runs for visible schedules
	for i := range pageSchedules {
		s := &pageSchedules[i]
		if err := populateRecentRuns(ctx, p.temporalUIBaseURL, s); err != nil {
			return htmlutil.TableData{}, fmt.Errorf("failed to populate recent runs for schedule %s: %w", s.ID, err)
		}
	}

	// Convert to table rows
	rows := make([]any, len(pageSchedules))
	for i, s := range pageSchedules {
		rows[i] = map[string]any{
			"schedule_id":      s.ID,
			"workflow_name":    s.WorkflowName,
			"status":           s.Status,
			"is_paused":        s.IsPaused,
			"schedule_spec":    formatScheduleSpec(s.CronExpressions, s.Intervals),
			"cron_expressions": s.CronExpressions,
			"intervals":        s.Intervals,
			"recent_runs":      s.RecentRuns,
			"temporal_url":     s.TemporalURL,
		}
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: totalItems,
	}, nil
}

func formatScheduleSpec(cronExpressions, intervals []string) string {
	if len(cronExpressions) > 0 {
		return cronExpressions[0]
	}
	if len(intervals) > 0 {
		return intervals[0]
	}
	return ""
}

func (p *schedulesTableProvider) createSchedulesTable() (*htmlutil.Table, error) {
	// Build workflow name options for filter dropdown
	workflowOptions := make(map[string]string)
	for _, schedule := range p.schedules {
		workflowOptions[schedule.WorkflowName] = schedule.WorkflowName
	}

	// Status options
	statusOptions := map[string]string{
		"RUNNING": "Running",
		"PAUSED":  "Paused",
	}

	// Field formatters for custom rendering
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"status": func(value any) template.HTML {
			status, ok := value.(string)
			if !ok {
				return template.HTML("")
			}
			if status == "PAUSED" {
				return template.HTML(`<nve-badge color="yellow-amber">Paused</nve-badge>`)
			}
			return template.HTML(`<nve-badge color="green-grass">Running</nve-badge>`)
		},
		"recent_runs": func(value any) template.HTML {
			runs, ok := value.([]scheduleRunInfo)
			if !ok || len(runs) == 0 {
				return template.HTML(`<span nve-text="muted">No recent runs</span>`)
			}

			var html strings.Builder
			html.WriteString(`<div nve-layout="row gap:xxs" style="flex-wrap: wrap">`)
			for i, run := range runs {
				var colorVar, icon string
				switch run.Status {
				case "COMPLETED":
					colorVar = "var(--nve-ref-color-green-grass-1100)"
					icon = "checkmark-circle"
				case "FAILED":
					colorVar = "var(--nve-ref-color-red-tomato-1100)"
					icon = "x-circle"
				case "RUNNING":
					colorVar = "var(--nve-ref-color-blue-cobalt-1100)"
					icon = "running"
				default:
					colorVar = "var(--nve-ref-color-gray-slate-1100)"
					icon = "circle-dash"
				}

				// Generate unique ID for tooltip content
				tooltipContentID := fmt.Sprintf("recent-run-tooltip-%d-%d", time.Now().UnixNano(), i)

				// Build tooltip content with maestro-temporal-status-tag and start time
				// Runs are sorted newest first, so the leftmost run is the most recent.
				mostRecentLabel := ""
				if i == 0 {
					mostRecentLabel = `<div nve-layout="row gap:xs align:vertical-center"><nve-badge color="blue-cobalt">Most recent run</nve-badge></div>`
				}
				clickHint := ""
				if run.TemporalURL != "" {
					clickHint = `<div style="margin-top: 4px; font-size: 0.75rem; opacity: 0.7">Click to view workflow</div>`
				}
				tooltipContent := fmt.Sprintf(`<div nve-layout="column gap:xs">%s<div nve-layout="row gap:xs align:vertical-center"><strong>Started:</strong><time-renderer timestamp="%s"></time-renderer></div><div nve-layout="row gap:xs align:vertical-center"><strong>Status:</strong><maestro-temporal-status-tag status="%s" size="sm"></maestro-temporal-status-tag></div><div nve-layout="row gap:xs"><strong>Workflow:</strong><span style="max-width: 200px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap">%s</span></div>%s</div>`,
					mostRecentLabel, run.StartTime.Format(time.RFC3339Nano), run.Status, run.WorkflowID, clickHint)

				// Hidden tooltip content element
				fmt.Fprintf(&html, `<div id="%s" style="display: none">%s</div>`, tooltipContentID, tooltipContent)

				if run.TemporalURL != "" {
					fmt.Fprintf(&html, `<a href="%s" target="_blank" rel="noopener noreferrer" style="cursor: pointer"><nve-icon-button container="flat" icon-name="%s" style="--color: %s" interestfor="schedules-recent-runs-tooltip" data-tooltip-content-id="%s"></nve-icon-button></a>`, run.TemporalURL, icon, colorVar, tooltipContentID)
				} else {
					fmt.Fprintf(&html, `<nve-icon-button container="flat" icon-name="%s" aria-label="Workflow run details" style="cursor: help; --color: %s" interestfor="schedules-recent-runs-tooltip" data-tooltip-content-id="%s"></nve-icon-button>`, icon, colorVar, tooltipContentID)
				}
			}
			html.WriteString(`</div>`)
			return template.HTML(html.String())
		},
	}

	columns := []htmlutil.Column{
		{
			ID:                                   "schedule_id",
			Header:                               "Schedule ID",
			Field:                                "schedule_id",
			Sortable:                             true,
			Filterable:                           true,
			FilterType:                           "text",
			ShowCopyButtonWithFullContentTooltip: true,
		},
		{
			ID:          "status",
			Header:      "Status",
			Field:       "status",
			Sortable:    true,
			Filterable:  true,
			FilterType:  "select",
			EnumOptions: statusOptions,
			Width:       "120px",
		},
		{
			ID:          "workflow_name",
			Header:      "Workflow",
			Field:       "workflow_name",
			Sortable:    true,
			Filterable:  true,
			FilterType:  "select",
			EnumOptions: workflowOptions,
		},
		{
			ID:         "schedule_spec",
			Header:     "Interval",
			Field:      "schedule_spec",
			Sortable:   false,
			Filterable: false,
			Width:      htmlutil.DurationColumnWidth,
		},
		{
			ID:         "recent_runs",
			Header:     "Recent Runs",
			Field:      "recent_runs",
			Sortable:   false,
			Filterable: false,
			Width:      "215px",
		},
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:              "schedules",
		BasePath:        "/debug/schedules",
		Columns:         columns,
		PageSizes:       []int{25, 50, 100, 250},
		DefaultSort:     &htmlutil.SortOption{Column: "schedule_id", Direction: htmlutil.SortAsc},
		FieldFormatters: fieldFormatters,
		ExtraQueryParams: []string{
			router.TenantQueryParam,
		},
		RowActions: []htmlutil.RowAction{
			{
				IconName:        "maestro-temporal",
				Label:           "Open in Temporal",
				HiddenFromTable: p.temporalUIBaseURL == "",
				Href: func(row any) string {
					m, ok := row.(map[string]any)
					if !ok {
						return ""
					}
					u, _ := m["temporal_url"].(string)
					return u
				},
				HtmlAttrs: func(row any) map[string]string {
					return map[string]string{
						"target": "_blank",
						"rel":    "noopener noreferrer",
					}
				},
			},
		},
	}, p)
}

func fetchAllSchedules(ctx context.Context, temporalUIBaseURL string) ([]scheduleForUI, error) {
	temporalClient := temporalutil.ClientFromContext(ctx)
	if temporalClient == nil {
		return nil, fmt.Errorf("temporal client not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String()
	tenantID := tenant.DefaultTenantID
	if tenantCtx := tenant.FromContext(ctx); tenantCtx != nil && tenantCtx.TenantID != "" {
		tenantID = tenantCtx.TenantID
	}
	query := fmt.Sprintf("`%s`=%q", core.SearchAttributeTenantUUID, tenantUUID)
	if tenantUUID == tenant.DefaultTenantUUID.String() {
		query = fmt.Sprintf("(`%s`=%q OR `%s` is null)", core.SearchAttributeTenantUUID, tenantUUID, core.SearchAttributeTenantUUID)
	}
	iter, err := temporalClient.ScheduleClient().List(ctx, client.ScheduleListOptions{Query: query})
	if err != nil {
		return nil, fmt.Errorf("failed to list schedules: %w", err)
	}

	var ids []string
	for iter.HasNext() {
		schedule, err := iter.Next()
		if err != nil {
			return nil, fmt.Errorf("failed to iterate schedules: %w", err)
		}
		ids = append(ids, schedule.ID)
	}

	// The response from Schedule.List already includes the fields we need, like
	// `Paused` and even `RecentActions`, but it's only eventually consistent
	// and lags the true state by at least a few seconds. Directly fetch the
	// current state so we don't confuse anyone who is making changes by showing
	// them stale state.
	schedules := make([]scheduleForUI, 0, len(ids))
	for _, id := range ids {
		originalID, ok := core.ScheduleOriginalIDForTenant(id, tenantUUID, tenantID)
		if !ok {
			continue
		}
		desc, err := temporalClient.ScheduleClient().GetHandle(ctx, id).Describe(ctx)
		if err != nil {
			return nil, fmt.Errorf("error describing schedule %s: %w", id, err)
		}
		schedules = append(schedules, parseScheduleDescription(id, originalID, desc, temporalUIBaseURL))
	}

	return schedules, nil
}

func parseScheduleDescription(scheduleID, displayID string, desc *client.ScheduleDescription, temporalUIBaseURL string) scheduleForUI {
	scheduleUI := scheduleForUI{
		ID:              displayID,
		FullID:          scheduleID,
		Status:          "RUNNING",
		IsPaused:        desc.Schedule.State.Paused,
		CronExpressions: []string{},
		Intervals:       []string{},
		RecentRuns:      []scheduleRunInfo{},
	}
	if temporalUIBaseURL != "" {
		scheduleUI.TemporalURL = temporalUIBaseURL + "schedules/" + url.PathEscape(scheduleID)
	}

	if scheduleUI.IsPaused {
		scheduleUI.Status = "PAUSED"
	}

	if desc.Schedule.Spec != nil {
		scheduleUI.CronExpressions = desc.Schedule.Spec.CronExpressions
		for _, interval := range desc.Schedule.Spec.Intervals {
			scheduleUI.Intervals = append(scheduleUI.Intervals, interval.Every.String())
		}
	}

	if action, ok := desc.Schedule.Action.(*client.ScheduleWorkflowAction); ok {
		if wf, ok := action.Workflow.(string); ok {
			scheduleUI.WorkflowName = wf
		}
	}

	return scheduleUI
}

// populateRecentRuns fetches recent runs by querying workflow executions
// directly so results are always fresh. ScheduleDescription.Info.RecentActions
// is updated by Temporal's schedule server and can lag by ~30 minutes.
func populateRecentRuns(ctx context.Context, temporalUIBaseURL string, scheduleUI *scheduleForUI) error {
	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return fmt.Errorf("temporal client not configured")
	}
	resp, err := tc.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
		Query:    fmt.Sprintf("TemporalScheduledById = '%s'", temporalutil.EscapeVisibilityValue(scheduleUI.FullID)),
		PageSize: 5,
	})
	if err != nil {
		return fmt.Errorf("failed to list workflow executions: %w", err)
	}

	sort.Slice(resp.Executions, func(i, j int) bool {
		return resp.Executions[i].StartTime.AsTime().After(resp.Executions[j].StartTime.AsTime())
	})
	for _, wf := range resp.Executions {
		runID := wf.Execution.RunId
		workflowID := wf.Execution.WorkflowId
		startTime := wf.StartTime.AsTime()
		status := htmlutil.TemporalStatusString(wf.Status)

		var duration time.Duration
		if status == "RUNNING" {
			duration = time.Since(startTime)
		} else if wf.CloseTime != nil {
			duration = wf.CloseTime.AsTime().Sub(startTime)
		}

		runInfo := scheduleRunInfo{
			WorkflowID: workflowID,
			StartTime:  startTime,
			Status:     status,
			Duration:   duration,
		}
		if temporalUIBaseURL != "" {
			runInfo.TemporalURL = fmt.Sprintf("%sworkflows/%s/%s", temporalUIBaseURL, url.PathEscape(workflowID), url.PathEscape(runID))
		}
		scheduleUI.RecentRuns = append(scheduleUI.RecentRuns, runInfo)
	}
	return nil
}
