// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func screenTestRunToMap(run *ScreenTestRun) (map[string]any, error) {
	var phaseCount, resultGroups int
	if run.PhaseCount != nil {
		phaseCount = *run.PhaseCount
	}
	if run.ResultGroupsCount != nil {
		resultGroups = *run.ResultGroupsCount
	}

	var nc NodeCounts
	if run.NodeCount != nil {
		nc.Total = *run.NodeCount
	}
	if run.PassedNodeCount != nil {
		nc.Passed = *run.PassedNodeCount
	}
	if run.FailedNodeCount != nil {
		nc.Failed = *run.FailedNodeCount
	}
	nc.Unknown = max(0, nc.Total-nc.Passed-nc.Failed)
	nc.Processed = nc.Passed + nc.Failed

	var failSummaries []FailSummary
	if len(run.FailSummaries) > 0 {
		if err := json.Unmarshal(run.FailSummaries, &failSummaries); err != nil {
			return nil, fmt.Errorf("failed to unmarshal fail_summaries for run %s: %w", run.RunID, err)
		}
	}

	isCompleted := run.Status == ScreenTestRunStatusCompleted
	var convergedList []ResultGroup
	if isCompleted && len(run.ConvergedList) > 0 {
		if err := json.Unmarshal(run.ConvergedList, &convergedList); err != nil {
			return nil, fmt.Errorf("failed to unmarshal converged_list for run %s: %w", run.RunID, err)
		}
	}

	return map[string]any{
		"workflow":          run.WorkflowID,
		"run_id":            run.RunID,
		"script_entrypoint": run.ScriptName + " → " + run.EntrypointName,
		"workflow_status":   run.Status,
		"requested_by":      run.RequestedBy,
		"tags":              run.Tags,
		"hostname":          run.NodeHostnames,
		"created_at":        run.CreatedAt,
		"progress": map[string]any{
			"phases": phaseCount,
			"groups": resultGroups,
		},
		"node_counts": nc,
		"results": map[string]any{
			"is_completed":   isCompleted,
			"result_groups":  resultGroups,
			"converged_list": convergedList,
			"fail_summaries": failSummaries,
			"processed":      nc.Processed,
		},
		"actions": map[string]any{
			"workflow_id":     run.WorkflowID,
			"run_id":          run.RunID,
			"workflow_status": run.Status,
			"started_at":      run.StartedAt,
			"completed_at":    run.CompletedAt,
		},
	}, nil
}

const (
	tagMaxWidth        = "180px"
	tagColumnMinWidth  = "220px"
	nodeColumnWidth    = "180px"
	cellClampMaxHeight = 120
)

var screenTestRunStatusFilterOptions = map[string]string{
	string(ScreenTestRunStatusNotStarted): "Not Started",
	string(ScreenTestRunStatusRunning):    "Running",
	string(ScreenTestRunStatusCompleted):  "Completed",
	string(ScreenTestRunStatusFailed):     "Failed",
	string(ScreenTestRunStatusCanceled):   "Canceled",
	string(ScreenTestRunStatusTerminated): "Terminated",
	string(ScreenTestRunStatusTimedOut):   "Timed Out",
}

// screenTestListProvider implements htmlutil.DataProvider for the screentest list page,
// delegating filtering, sorting, and pagination to the database.
type screenTestListProvider struct {
	pool pgConn
}

func (p *screenTestListProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	var createdAfter, createdBefore time.Time
	if timeFilter := req.Filters["created_at"]; timeFilter != "" {
		if days := parseRelativeDays(timeFilter); days > 0 {
			createdBefore = time.Now()
			createdAfter = createdBefore.AddDate(0, 0, -days)
		}
	}

	var statuses []ScreenTestRunStatus
	for _, s := range normalizeStrings(strings.Split(req.Filters["workflow_status"], ",")) {
		if !strings.EqualFold(s, "ALL") {
			if _, ok := screenTestRunStatusFilterOptions[s]; ok {
				statuses = append(statuses, ScreenTestRunStatus(s))
			}
		}
	}

	var requestedBy []string
	if rb := strings.TrimSpace(req.Filters["requested_by"]); rb != "" {
		requestedBy = []string{rb}
	}

	var tags []string
	if tagStr := req.Filters["tags"]; tagStr != "" {
		for _, t := range strings.Split(tagStr, ",") {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				tags = append(tags, trimmed)
			}
		}
	}

	nodeHostnamePrefix := strings.TrimSpace(req.Filters["hostname"])

	var scriptNames, entrypointNames []string
	if se := req.Filters["script_entrypoint"]; se != "" {
		parts := strings.SplitN(se, " → ", 2)
		if len(parts) == 2 {
			scriptNames = []string{parts[0]}
			entrypointNames = []string{parts[1]}
		}
	}

	userEmail := auth.UserIDFromContext(ctx)

	var subscribedBy string
	if req.Filters["subscribe"] == "true" && userEmail != "" {
		subscribedBy = userEmail
	}

	result, err := GetScreenTestOrchestrationRuns(ctx, p.pool, GetScreenTestOrchestrationRunsArgs{
		CreatedAfter:       createdAfter,
		CreatedBefore:      createdBefore,
		Statuses:           statuses,
		RequestedBy:        requestedBy,
		Tags:               tags,
		NodeHostnamePrefix: nodeHostnamePrefix,
		ScriptName:         scriptNames,
		EntrypointName:     entrypointNames,
		SubscribedBy:       subscribedBy,
		PageSize:           req.PageSize,
		Page:               req.Page,
		CreatedAtSortDir:   string(req.SortDir),
	})
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to query screentest runs: %w", err)
	}
	var subscribed map[string]bool
	if userEmail == "" {
		slog.Warn("unauthenticated request to screen test list, skipping subscription lookup")
		subscribed = map[string]bool{}
	} else {
		runIDs := make([]string, 0, len(result.ScreenTestRuns))
		for _, run := range result.ScreenTestRuns {
			runIDs = append(runIDs, run.RunID)
		}
		var subErr error
		subscribed, subErr = GetSubscribedRunIDs(ctx, p.pool, userEmail, runIDs)
		if subErr != nil {
			return htmlutil.TableData{}, fmt.Errorf("failed to load subscription state: %w", subErr)
		}
	}
	rows := make([]any, 0, len(result.ScreenTestRuns))
	for _, run := range result.ScreenTestRuns {
		row, err := screenTestRunToMap(&run)
		if err != nil {
			return htmlutil.TableData{}, err
		}
		row["subscribe"] = map[string]any{
			"run_id":     run.RunID,
			"subscribed": subscribed[run.RunID],
		}
		rows = append(rows, row)
	}
	return htmlutil.TableData{Rows: rows, TotalItems: result.TotalResults}, nil
}

// handleScreenTestList displays the paginated list of ScreenTest runs from the database.
func (m *Module) handleScreenTestList(w http.ResponseWriter, r *http.Request) {
	temporalBase := htmlutil.AuthorizedTemporalUIBaseURL(r.Context())
	grafanaBase := m.workflowLogsBaseURL
	tenantID := tenant.IdentifierFromContext(r.Context())

	scriptEntrypointPairs, err := GetScreenTestScriptEntrypointPairs(r.Context(), m.pool)
	if err != nil {
		m.logger.Error("failed to load script/entrypoint pairs", "error", err)
	}
	// EnumOptions maps filter value -> display text. The filter value submitted by the
	// dropdown is the same string as what's displayed, so key and value are identical.
	scriptEntrypointOptions := make(map[string]string, len(scriptEntrypointPairs))
	for _, p := range scriptEntrypointPairs {
		label := p.ScriptName + " → " + p.EntrypointName
		scriptEntrypointOptions[label] = label
	}

	table, err := htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "screen-test-list",
		BasePath: "/screen-test",
		DefaultSort: &htmlutil.SortOption{
			Column:    "created_at",
			Direction: htmlutil.SortDesc,
		},
		Columns: []htmlutil.Column{
			{
				ID:          "subscribe",
				Header:      "Favorites",
				Field:       "subscribe",
				Width:       "120px",
				Pinned:      true,
				Filterable:  true,
				FilterType:  "select",
				EnumOptions: map[string]string{"true": "Starred"},
			},
			{
				ID:          "workflow",
				Header:      "Workflow",
				Field:       "workflow",
				WrapContent: true,
				Href: func(row any) string {
					rowMap, _ := row.(map[string]any)
					workflowID, _ := rowMap["workflow"].(string)
					runID, _ := rowMap["run_id"].(string)
					return "/screen-test/status/" + workflowID + "?runID=" + runID
				},
			},
			{
				ID:                                   "run_id",
				Header:                               "Run ID",
				Field:                                "run_id",
				ShowCopyButtonWithFullContentTooltip: true,
			},
			{
				ID:          "script_entrypoint",
				Header:      "Script / Entrypoint",
				Field:       "script_entrypoint",
				Filterable:  true,
				FilterType:  "select",
				EnumOptions: scriptEntrypointOptions,
				WrapContent: true,
			},
			{
				ID:                "workflow_status",
				Header:            "Workflow Status",
				Field:             "workflow_status",
				Width:             "140px",
				Filterable:        true,
				FilterType:        "select",
				EnumOptions:       screenTestRunStatusFilterOptions,
				MultiSelectFilter: true,
			},
			{
				ID:         "requested_by",
				Header:     "Requested By",
				Field:      "requested_by",
				Width:      "160px",
				Filterable: true,
				FilterType: "text",
			},
			{
				ID:                "hostname",
				Header:            "Hostname",
				Field:             "hostname",
				Filterable:        true,
				FilterType:        "text",
				FilterDescription: "Filter by hostname prefix",
				MinWidth:          nodeColumnWidth,
			},
			{
				ID:                "tags",
				Header:            "Tags",
				Field:             "tags",
				Filterable:        true,
				FilterType:        "text",
				FilterDescription: "Comma-separated tags",
				MinWidth:          tagColumnMinWidth,
				WrapContent:       true,
			},
			{
				ID:                 "created_at",
				Header:             "Created At",
				Field:              "created_at",
				Width:              htmlutil.TimestampColumnWidth,
				Sortable:           true,
				Filterable:         true,
				FilterType:         "select",
				QuickFilter:        true,
				QuickFilterTooltip: "Filter by time range",
				QuickFilterOptions: []htmlutil.QuickFilterOpt{
					{Label: "Last 7 days", FilterValue: "7d"},
					{Label: "Last 14 days", FilterValue: "14d"},
					{Label: "Last 30 days", FilterValue: "30d"},
					{Label: "Last 90 days", FilterValue: "90d"},
				},
			},
			{ID: "progress", Header: "Progress", Field: "progress", Width: "140px"},
			{ID: "node_counts", Header: "Nodes", Field: "node_counts", Width: "140px"},
			{ID: "results", Header: "Results", Field: "results"},
			{ID: "actions", Header: "Actions", Field: "actions", Pinned: true},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			"subscribe": func(value any) template.HTML {
				data, _ := value.(map[string]any)
				runID, _ := data["run_id"].(string)
				subscribed, _ := data["subscribed"].(bool)
				iconName := "star-stroke"
				statusAttr := ""
				title := "Favorite"
				if subscribed {
					iconName = "star"
					statusAttr = ` status="warning"`
					title = "Unfavorite"
				}
				return template.HTML(fmt.Sprintf(`
<nve-button container="flat" size="sm" aria-label="%s" title="%s" data-run-id="%s" onclick="toggleListSubscription(event, this)">
    <nve-icon name="%s" size="sm"%s></nve-icon>
</nve-button>`,
					title, title, html.EscapeString(runID), iconName, statusAttr,
				))
			},
			"workflow": func(value any) template.HTML {
				workflowID, _ := value.(string)
				return template.HTML(html.EscapeString(workflowID))
			},
			"script_entrypoint": func(value any) template.HTML {
				raw, _ := value.(string)
				parts := strings.SplitN(raw, " → ", 2)
				if len(parts) != 2 || parts[0] == "" {
					return ""
				}
				return template.HTML(fmt.Sprintf(`<span nve-text="body sm">%s → %s</span>`,
					html.EscapeString(parts[0]), html.EscapeString(parts[1])))
			},
			"workflow_status": func(value any) template.HTML {
				status, _ := value.(ScreenTestRunStatus)
				switch status {
				case ScreenTestRunStatusNotStarted:
					return `<nve-badge status="scheduled">Not Started</nve-badge>`
				case ScreenTestRunStatusRunning:
					return `<nve-badge status="running">Running</nve-badge>`
				case ScreenTestRunStatusCompleted:
					return `<nve-badge status="finished">Completed</nve-badge>`
				case ScreenTestRunStatusFailed:
					return `<nve-badge status="failed">Failed</nve-badge>`
				case ScreenTestRunStatusCanceled:
					return `<nve-badge status="stopping">Canceled</nve-badge>`
				case ScreenTestRunStatusTerminated:
					return `<nve-badge status="ignored">Terminated</nve-badge>`
				case ScreenTestRunStatusTimedOut:
					return `<nve-badge status="warning">Timed Out</nve-badge>`
				default:
					return template.HTML(fmt.Sprintf(`<nve-badge>%s</nve-badge>`, html.EscapeString(string(status))))
				}
			},
			"requested_by": func(value any) template.HTML {
				s, _ := value.(string)
				if s == "" {
					return `<span nve-text="body muted">—</span>`
				}
				return template.HTML(html.EscapeString(s))
			},
			"tags": func(value any) template.HTML {
				tags, _ := value.([]string)
				var b strings.Builder
				fmt.Fprintf(&b, `<maestro-clamp max-height="%d"><div nve-layout="row gap:xs align:wrap" style="padding:5px 0">`, cellClampMaxHeight)
				for _, tag := range tags {
					fmt.Fprintf(&b, `
<nve-tag style="--height:auto; --max-width:`+tagMaxWidth+`">
	<span style="white-space:normal;overflow-wrap:break-word;padding:6px 8px;display:block">%s</span>
</nve-tag>`,
						html.EscapeString(tag),
					)
				}
				b.WriteString(`</div></maestro-clamp>`)
				return template.HTML(b.String())
			},
			// TODO: compress large hostname lists into hostlist bracket-range (e.g. node[001-003]) to avoid a <span> per hostname
			"hostname": func(value any) template.HTML {
				hostnames, _ := value.([]string)
				if len(hostnames) == 0 {
					return `<span nve-text="body muted">—</span>`
				}
				var b strings.Builder
				fmt.Fprintf(&b, `<maestro-clamp max-height="%d"><div nve-layout="column gap:xs" style="padding:5px 0">`, cellClampMaxHeight)
				for _, h := range hostnames {
					fmt.Fprintf(
						&b, `<span nve-text="body sm" style="white-space:nowrap">%s</span>`,
						html.EscapeString(h),
					)
				}
				b.WriteString(`</div></maestro-clamp>`)
				return template.HTML(b.String())
			},
			"created_at": func(value any) template.HTML {
				t, _ := value.(time.Time)
				return htmlutil.RenderTime(t)
			},
			"progress": func(value any) template.HTML {
				data, _ := value.(map[string]any)
				phases, _ := data["phases"].(int)
				groups, _ := data["groups"].(int)
				phaseSuffix, groupSuffix := "phases", "groups"
				if phases == 1 {
					phaseSuffix = "phase"
				}
				if groups == 1 {
					groupSuffix = "group"
				}
				return template.HTML(fmt.Sprintf(`
<div nve-layout="column gap:xs align:horizontal-center">
	<span nve-text="body sm">%d %s</span>
	<span nve-text="body xs muted">%d %s passed</span>
</div>`,
					phases, phaseSuffix, groups, groupSuffix,
				))
			},
			"node_counts": func(value any) template.HTML {
				nc, _ := value.(NodeCounts)
				nodeRowStyle := func(count int, dot, color string) (string, string) {
					if count != 0 {
						return dot, color
					}
					return "muted", "inherit"
				}
				row := func(dotStatus, label, color string, count int) string {
					return fmt.Sprintf(`
<div nve-layout="row gap:xs align:vertical-center" style="white-space:nowrap">
	<nve-dot status="%s"></nve-dot>
	<span style="font-size:var(--nve-ref-font-size-100);color:%s">%d %s</span>
</div>`,
						dotStatus, color, count, label,
					)
				}
				passedDot, passedColor := nodeRowStyle(nc.Passed, "finished", "var(--nve-ref-color-green-grass-1100)")
				failedDot, failedColor := nodeRowStyle(nc.Failed, "failed", "var(--nve-ref-color-red-cardinal-1100)")
				unknownDot, unknownColor := nodeRowStyle(nc.Unknown, "warning", "var(--nve-ref-color-yellow-nova-800)")
				var nb strings.Builder
				nb.WriteString(`<div nve-layout="column gap:xs pad:xs">`)
				fmt.Fprintf(&nb, `<span nve-text="body xs muted">%d total</span>`, nc.Total)
				nb.WriteString(row(passedDot, "passed", passedColor, nc.Passed))
				nb.WriteString(row(failedDot, "failed", failedColor, nc.Failed))
				nb.WriteString(row(unknownDot, "unknown", unknownColor, nc.Unknown))
				nb.WriteString(`</div>`)
				return template.HTML(nb.String())
			},
			"results": func(value any) template.HTML {
				data, _ := value.(map[string]any)
				isCompleted, _ := data["is_completed"].(bool)
				resultGroups, _ := data["result_groups"].(int)
				convergedList, _ := data["converged_list"].([]ResultGroup)
				failSummaries, _ := data["fail_summaries"].([]FailSummary)
				processed, _ := data["processed"].(int)

				var b strings.Builder
				fmt.Fprintf(&b, `<maestro-clamp max-height="%d"><div nve-layout="column gap:xs" style="padding:5px 0">`, cellClampMaxHeight)
				if isCompleted {
					if len(convergedList) > 0 {
						groupSuffix := "groups"
						if resultGroups == 1 {
							groupSuffix = "group"
						}
						fmt.Fprintf(&b, `
<span style="color:var(--nve-ref-color-green-grass-1100)">
	%d final %s
</span>`,
							resultGroups, groupSuffix)
					}
				} else {
					nodeSuffix := "nodes"
					if processed == 1 {
						nodeSuffix = "node"
					}
					fmt.Fprintf(&b, `<span nve-text="body sm">%d %s</span>`, processed, nodeSuffix)
				}
				for _, fs := range failSummaries {
					fmt.Fprintf(&b, `
<span style="color:var(--nve-ref-color-red-cardinal-1100);overflow-wrap:break-word;white-space:normal">
	%d failed: %s
</span>`,
						len(fs.Nodes), html.EscapeString(fs.Reason))
				}
				b.WriteString(`</div></maestro-clamp>`)
				return template.HTML(b.String())
			},
			"actions": screenTestRunActions(tenantID, temporalBase, grafanaBase),
		},
	}, &screenTestListProvider{pool: m.pool})
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to create screen test list table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create screen test list table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_list.html", htmlutil.MapPage{
			"Title": "Screen Test Runs",
			"Table": tableHTML,
		})
	}
	table.CreateHandler(pageRenderer)(w, r)
}

// cancelRunConfirmJS is the submit handler that asks before cancelling a run.
// strconv.Quote yields a safe double-quoted JS string literal; callers placing
// it in raw HTML must additionally HTML-escape it.
func cancelRunConfirmJS(workflowID string) string {
	return fmt.Sprintf("return confirm(%s)", strconv.Quote("Are you sure you want to cancel this workflow ("+workflowID+")?"))
}

// screenTestRunActions renders a run's action buttons. Every URL carries the
// tenant the page was rendered for, since a copied link, a new tab and a form
// submit all skip the layout's click handler.
func screenTestRunActions(tenantID, temporalBase, grafanaBase string) func(any) template.HTML {
	return func(value any) template.HTML {
		data, _ := value.(map[string]any)
		workflowID, _ := data["workflow_id"].(string)
		runID, _ := data["run_id"].(string)
		status, _ := data["workflow_status"].(ScreenTestRunStatus)
		startedAt, _ := data["started_at"].(*time.Time)
		completedAt, _ := data["completed_at"].(*time.Time)

		wfEsc := html.EscapeString(workflowID)
		runEsc := html.EscapeString(runID)
		isRunning := status == ScreenTestRunStatusRunning

		cancelDisabled := ""
		if !isRunning {
			cancelDisabled = " disabled"
		}

		var b strings.Builder
		b.WriteString(`<div nve-layout="row gap:xs align:start align:wrap" style="padding:5px 0">`)

		fmt.Fprintf(&b, `
<nve-button size="sm" popovertarget="clone-dropdown-%s">
	<nve-icon name="copy"></nve-icon>Clone
</nve-button>
<nve-dropdown id="clone-dropdown-%s">
	<nve-menu>
		<nve-menu-item>
			<a href="%s">
				<nve-icon name="clipboard"></nve-icon>Clone with node configuration
			</a>
		</nve-menu-item>
		<nve-menu-item>
			<a href="%s">
				<nve-icon name="copy"></nve-icon>Clone without node configuration
			</a>
		</nve-menu-item>
	</nve-menu>
</nve-dropdown>`,
			wfEsc, wfEsc, html.EscapeString(cloneRunHref(workflowID, true, tenantID)), html.EscapeString(cloneRunHref(workflowID, false, tenantID)),
		)

		fmt.Fprintf(&b, `
<form action="%s" method="POST"
	onsubmit="%s">
	<nve-button size="sm" interaction="destructive" type="submit"%s>
		<nve-icon name="cancel"></nve-icon>Cancel
	</nve-button>
</form>`,
			html.EscapeString(cancelRunAction(workflowID, runID, tenantID)), html.EscapeString(cancelRunConfirmJS(workflowID)), cancelDisabled,
		)

		if temporalBase != "" {
			var timeAttrs string
			if startedAt != nil {
				timeAttrs += fmt.Sprintf(`start-time="%d" `, startedAt.UnixMilli())
			}
			if completedAt != nil {
				timeAttrs += fmt.Sprintf(`end-time="%d"`, completedAt.UnixMilli())
			}
			fmt.Fprintf(&b, `
<temporal-button
	workflow-id="%s"
	run-id="%s"
	temporal-ui-base-path="%s"
	grafana-base-path="%s"
	%s
	not-script-workflow
	wrap
	small>
</temporal-button>`,
				wfEsc, runEsc, html.EscapeString(temporalBase), html.EscapeString(grafanaBase), strings.TrimSpace(timeAttrs))

		}

		b.WriteString(`</div>`)
		return template.HTML(b.String())
	}
}

// cancelRunAction is the Cancel form's action. The layout's click handler
// scopes links to the tenant but never sees a form submit, and a POST without
// the tenant is served as the default tenant.
func cancelRunAction(workflowID, runID, tenantID string) string {
	return tenantScopedPath("/screen-test/cancel/"+url.PathEscape(workflowID)+"/"+url.PathEscape(runID), tenantID)
}

func cloneRunHref(workflowID string, includeNodes bool, tenantID string) string {
	return tenantScopedPath(fmt.Sprintf("/screen-test/new/clone/%s?includeNodes=%t", url.PathEscape(workflowID), includeNodes), tenantID)
}
