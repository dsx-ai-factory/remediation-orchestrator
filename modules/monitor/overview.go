// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package monitor

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

type overviewPage struct {
	datacenter           string
	history              *history.Module
	ticketPrefixURLMap   map[string]ticketSettings
	temporalUIBasePath   string
	workflowLogsBaseURL  string
	dashboardLinks       []DashboardLinkConfig
	hostnameGroupPattern string
	hostnameGroupLabel   string
}

const (
	STATUS_OPEN                  = "OPEN"
	STATUS_CLOSED                = "CLOSED"
	STATUS_CUSTOMER_VERIFICATION = "CUSTOMER VERIFICATION"
	STATUS_WAITING_FOR_CUSTOMER  = "WAITING FOR CUSTOMER"
)

type documentLink struct {
	Title string
	URL   string
}

// getDocumentation returns the configured Jira queues for the overview page.
func (op *overviewPage) getDocumentation() []documentLink {
	projects := []string{}
	for prefix, config := range op.ticketPrefixURLMap {
		if !config.IsProvider {
			projects = append(projects, prefix)
		}
	}
	sort.Strings(projects)
	docList := make([]documentLink, 0, len(projects))
	for _, project := range projects {
		config := op.ticketPrefixURLMap[project]
		docList = append(docList, documentLink{
			Title: fmt.Sprintf("%s Ticket Queue", config.Prefix),
			URL:   fmt.Sprintf("%s/jira/servicedesk/projects/%s", strings.Replace(config.BaseURL, "/browse", "", 1), config.Prefix),
		})
	}
	return docList
}

// getDashboardLinks returns configured dashboard links in their declared order.
func (op *overviewPage) getDashboardLinks() []documentLink {
	links := make([]documentLink, 0, len(op.dashboardLinks))
	for _, configured := range op.dashboardLinks {
		links = append(links, documentLink{
			Title: configured.Title,
			URL: strings.ReplaceAll(
				configured.URL,
				"{datacenter}",
				url.QueryEscape(op.datacenter),
			),
		})
	}
	return links
}

// nodeEventTableProvider implements htmlutil.DataProvider and htmlutil.GroupedDataProvider.
type nodeEventTableProvider struct {
	history            *history.Module
	eventsByBreakfixID map[int][]*history.NodeHistory
}

// buildQuery translates a TableRequest into a BrokenNodesQuery.
func (dp *nodeEventTableProvider) buildQuery(req htmlutil.TableRequest) (history.BrokenNodesQuery, error) {
	q := history.BrokenNodesQuery{
		Page:           req.Page,
		PageSize:       req.PageSize,
		SortBy:         req.SortColumn,
		GroupBy:        req.GroupBy,
		GroupByPattern: req.GroupByPattern,
	}
	switch req.SortDir {
	case htmlutil.SortDesc:
		q.SortOrder = "DESC"
	case htmlutil.SortAsc:
		q.SortOrder = "ASC"
	}

	if hostname := strings.TrimSpace(req.Filters["hostname"]); hostname != "" {
		nf, err := slurmutil.NewNodeListFilter(hostname)
		if err != nil {
			return q, err
		}
		q.HostnameFilter = nf
	}
	if eventType := strings.TrimSpace(req.Filters["event_type"]); eventType != "" {
		q.EventType = eventType
	}
	if reason := strings.TrimSpace(req.Filters["entered_breakfix_reason"]); reason != "" {
		q.Reason = reason
		q.ReasonMatchesNoReason = strings.Contains("- no reason -", strings.ToLower(reason))
	}
	if serial := strings.TrimSpace(req.Filters["serial"]); serial != "" {
		q.Serial = serial
	}
	return q, nil
}

// brokenNodeToRow converts a BrokenNodeRow into a table row map.
func brokenNodeToRow(row *history.BrokenNodeRow) map[string]any {
	reasonValue := row.Reason
	if reasonValue == "" {
		reasonValue = "NO_REASON_PLACEHOLDER"
	}

	return map[string]any{
		"hostname":    row.Hostname,
		"serial":      row.Serial,
		"event_type":  row.EventType,
		"occurred_at": row.OccurredAt,
		"workflow_info": map[string]any{
			"workflow_id": row.WorkflowID,
			"run_id":      row.RunID,
		},
		"ticket_key":              row.Tags["ticket"],
		"ticket_status":           row.Tags["status"],
		"breakfix_id":             row.BreakfixID,
		"entered_breakfix_reason": reasonValue,
	}
}

// loadTimeline fetches all events for the breakfix IDs present in the given rows
// and stores them in dp.eventsByBreakfixID for timeline rendering.
func (dp *nodeEventTableProvider) loadTimeline(ctx context.Context, rows []*history.BrokenNodeRow) error {
	ids := make([]int, 0, len(rows))
	seen := map[int]bool{}
	for _, r := range rows {
		if r.BreakfixID > 0 && !seen[r.BreakfixID] {
			ids = append(ids, r.BreakfixID)
			seen[r.BreakfixID] = true
		}
	}
	events, err := dp.history.EventsByBreakfixIDs(ctx, ids)
	if err != nil {
		return err
	}
	dp.eventsByBreakfixID = events
	return nil
}

func (dp *nodeEventTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	q, err := dp.buildQuery(req)
	if err != nil {
		return htmlutil.TableData{}, err
	}
	totalCount, rows, err := dp.history.BrokenNodesPage(ctx, q)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("broken nodes page: %w", err)
	}
	if err := dp.loadTimeline(ctx, rows); err != nil {
		return htmlutil.TableData{}, fmt.Errorf("load timeline: %w", err)
	}

	tableRows := make([]any, len(rows))
	for i, row := range rows {
		tableRows[i] = brokenNodeToRow(row)
	}
	return htmlutil.TableData{
		TotalItems: totalCount,
		Rows:       tableRows,
	}, nil
}

func (dp *nodeEventTableProvider) GetGroupedData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.GroupedTableData, error) {
	q, err := dp.buildQuery(req)
	if err != nil {
		return htmlutil.GroupedTableData{}, err
	}
	summaries, rows, err := dp.history.BrokenNodesGroupedPage(ctx, q)
	if err != nil {
		return htmlutil.GroupedTableData{}, fmt.Errorf("broken nodes grouped page: %w", err)
	}
	if err := dp.loadTimeline(ctx, rows); err != nil {
		return htmlutil.GroupedTableData{}, fmt.Errorf("load timeline: %w", err)
	}

	groupSummaries := make([]htmlutil.GroupSummary, len(summaries))
	for i, s := range summaries {
		groupSummaries[i] = htmlutil.GroupSummary{
			Value:     s.Value,
			TotalRows: s.TotalRows,
		}
	}
	tableRows := make([]any, len(rows))
	for i, row := range rows {
		tableRows[i] = brokenNodeToRow(row)
	}
	return htmlutil.GroupedTableData{
		GroupSummaries: groupSummaries,
		Rows:           tableRows,
	}, nil
}

// getNodesTable creates and configures the nodes table
func (op *overviewPage) getNodesTable(r *http.Request) (*htmlutil.Table, error) {
	ctx := r.Context()
	// Create our data provider
	nodeEventProvider := &nodeEventTableProvider{history: op.history}

	// Hide the ticket column if the jira issue base URL is not set in module config
	jiraColumnClassOverride := ""
	if len(op.ticketPrefixURLMap) == 0 {
		jiraColumnClassOverride = "hidden"
	}

	// Use shared field formatters for custom rendering
	temporalBase := htmlutil.AuthorizedTemporalUIBaseURL(ctx)
	fieldFormatters := MonitorFieldFormatters(temporalBase, op.workflowLogsBaseURL, op.ticketPrefixURLMap)

	// Add a custom formatter for the timeline column that uses data from BrokenNodes
	fieldFormatters["timeline"] = func(value any) template.HTML {
		if breakfixID, ok := value.(int); ok && breakfixID > 0 {
			// Use events from the initial BrokenNodes query
			if events, exists := nodeEventProvider.eventsByBreakfixID[breakfixID]; exists {
				return generateTimelineHTML(events)
			}
		}
		return template.HTML(`<span class="text-xs text-gray-400">No timeline</span>`)
	}

	// Add a custom formatter for the entered breakfix reason column
	fieldFormatters["entered_breakfix_reason"] = func(value any) template.HTML {
		val, ok := value.(string)
		if !ok || val == "" || val == "NO_REASON_PLACEHOLDER" {
			return template.HTML("")
		}

		return template.HTML(template.HTMLEscapeString(val))
	}

	// Fetch all distinct event types from the database for the dropdown
	eventTypes, err := op.history.DistinctEventTypes(ctx)
	if err != nil {
		return nil, fmt.Errorf("error getting distinct event types: %w", err)
	}

	// Convert to map for enum options
	eventTypeOptions := map[string]string{}
	for _, eventType := range eventTypes {
		eventTypeOptions[eventType] = eventType
	}

	// Create our table
	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:              "node-events",
			BasePath:        "/monitor",
			PageSizes:       []int{25, 50, 100, 250},
			FieldFormatters: fieldFormatters,
			Columns: []htmlutil.Column{
				{
					ID:                "hostname",
					Header:            "Hostname",
					Field:             "hostname",
					Sortable:          true,
					Filterable:        true,
					FilterType:        "text",
					FilterDescription: slurmutil.NodeListFilterDescription,
					MinWidth:          "150px",
					MaxWidth:          "250px",
					Pinned:            true,
					Groupable:         op.hostnameGroupPattern != "",
					GroupByPattern:    op.hostnameGroupPattern,
					GroupByLabel:      op.hostnameGroupLabel,
					Href: func(row any) string {
						if m, ok := row.(map[string]any); ok {
							if hostname, ok := m["hostname"].(string); ok && hostname != "" {
								return monitorURL(r, "/monitor/node", url.Values{"nodeId": []string{hostname}})
							}
						}
						return ""
					},
				},
				{
					ID:         "serial",
					Header:     "Serial",
					Field:      "serial",
					Filterable: true,
					FilterType: "text",
					Width:      "160px",
					Href: func(row any) string {
						if m, ok := row.(map[string]any); ok {
							if serial, ok := m["serial"].(string); ok && serial != "" {
								return monitorURL(r, "/monitor/node", url.Values{"serial": []string{serial}})
							}
						}
						return ""
					},
				},
				{
					ID:         "occurred_at",
					Header:     "Last Event At",
					Field:      "occurred_at",
					Sortable:   true,
					Filterable: false,
					Width:      htmlutil.TimestampColumnWidth,
				},
				{
					ID:          "event_type",
					Header:      "State",
					Field:       "event_type",
					Sortable:    true,
					Filterable:  true,
					FilterType:  "select",
					Groupable:   true,
					EnumOptions: eventTypeOptions,
					Width:       htmlutil.EventTypeColumnWidth,
				},
				{
					ID:         "timeline",
					Header:     "Timeline",
					Field:      "breakfix_id",
					Sortable:   false,
					Filterable: false,
					Width:      "180px",
				},
				{
					ID:         "ticket_key",
					Header:     "Ticket",
					Field:      "ticket_key",
					Sortable:   false,
					Filterable: false,
					Class:      jiraColumnClassOverride,
					Width:      "160px",
				},
				{
					ID:         "ticket_status",
					Header:     "Ticket Status",
					Field:      "ticket_status",
					Sortable:   false,
					Filterable: false,
					Class:      jiraColumnClassOverride,
					MaxWidth:   "200px",
				},
				{
					ID:                                   "entered_breakfix_reason",
					Header:                               "Breakfix Reason",
					Field:                                "entered_breakfix_reason",
					Sortable:                             false,
					Filterable:                           true,
					FilterType:                           "text",
					ShowCopyButtonWithFullContentTooltip: true,
					Width:                                "minmax(100px, 1fr)",
				},
			},
			DefaultSort: &htmlutil.SortOption{
				Column:    "occurred_at",
				Direction: htmlutil.SortDesc,
			},
			RowActions:            overviewWorkflowInlineActions(temporalBase),
			RowContextMenuActions: overviewWorkflowRowActions(op.workflowLogsBaseURL),
			ExportFormats: []htmlutil.ExportFormat{
				{
					Format: "CSV",
					Options: []htmlutil.ExportOption{
						{Label: "Filtered", URL: "#"},
						{Label: "Full", URL: monitorURL(r, "/monitor", url.Values{"format": []string{"csv"}})},
					},
				},
			},
			ExtraQueryParams: []string{router.TenantQueryParam},
			ResizableColumns: true,
		},
		nodeEventProvider,
	)

	return table, err
}

// overviewWorkflowInlineActions returns inline Actions (icon buttons) for the main monitor table.
func overviewWorkflowInlineActions(temporalBase string) []htmlutil.RowAction {
	extract := htmlutil.ExtractNestedWorkflowIDs("workflow_info")
	return []htmlutil.RowAction{
		htmlutil.NewRowAction(htmlutil.Timeline(extract)),
		htmlutil.NewRowAction(htmlutil.TemporalWorkflow(temporalBase, extract)),
	}
}

// overviewWorkflowRowActions returns RowActions for the main monitor table overflow menu.
func overviewWorkflowRowActions(grafanaBase string) []htmlutil.RowAction {
	extract := htmlutil.ExtractNestedWorkflowIDs("workflow_info")
	return []htmlutil.RowAction{
		htmlutil.NewRowAction(htmlutil.Debug(extract)),
		htmlutil.NewRowAction(htmlutil.Grafana(grafanaBase, extract)),
	}
}

// getCurrentNodeStatus returns the event that represents the current node status
// If the latest event is a CLOSED event, then we need to find the event with a OPEN ticket
func getCurrentNodeStatus(events []*history.NodeHistory) (*history.NodeHistory, error) {
	if len(events) == 0 {
		return nil, fmt.Errorf("no events found")
	}
	// Sort the events by occurred_at time descending (newest first)
	sort.Slice(events, func(i, j int) bool {
		return events[i].OccurredAt.After(events[j].OccurredAt)
	})

	currentStateEvent := events[0]
	closedTickets := map[string]bool{}
	if currentStateEvent.Tags["resolved"] == "true" || currentStateEvent.Tags["status"] == "CLOSED" {
		for _, event := range events {
			if event.EventType == history.ASSIGNED_TO_ENGINEER || event.EventType == history.ASSIGNED_TO_OPERATOR || event.EventType == history.ASSIGNED_TO_PROVIDER {
				if event.Tags["resolved"] == "false" || (event.Tags["resolved"] == "" && event.Tags["status"] == "OPEN") {
					if event.Tags["ticket"] != "" && !closedTickets[event.Tags["ticket"]] {
						currentStateEvent = event
						break
					}
				}
				if event.Tags["ticket"] != "" && event.Tags["status"] == "CLOSED" {
					closedTickets[event.Tags["ticket"]] = true
				}
			}
		}
	}
	return currentStateEvent, nil
}
