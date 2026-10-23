// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"context"
	"embed"
	"fmt"
	"html"
	"html/template"
	"log"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

/*
ui.go includes the web handlers that produce HTML UI pages.
They are registered with the server mux and are accessible by HTTP request.
These functions are private. They begin with the prefix "ui" and are named to match their route.
*/

//go:embed templates/*
var templateFS embed.FS

// uiRegisterRoutes registers the modules UI routes
func (mod *Module) uiRegisterRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /history", rbac.ScopeNodeView, mod.uiHistory)
	mux.HandleFunc("GET /history/analytics", rbac.ScopeNodeView, mod.uiAnalytics)
}

// uiHistory renders the HTML list page.
func (mod *Module) uiHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Create node history table
	nodeHistoryTable, err := mod.createNodeHistoryTable(ctx)
	if err != nil {
		log.Printf("could not create node history table: %s", err.Error())
		http.Error(w, "Failed to create node history table", http.StatusInternalServerError)
		return
	}

	// Get total count of events for the header stats
	totalEvents, err := mod.TotalCount(ctx)
	if err != nil {
		log.Printf("could not get total node history events count: %s", err.Error())
		http.Error(w, "Failed to get total node history events count", http.StatusInternalServerError)
		return
	}

	// Render the table within the overview page
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/node_history_list.html", htmlutil.MapPage{
			"Table":              tableHTML,
			"Title":              "Node History Events",
			"TotalEvents":        totalEvents,
			"LastUpdated":        time.Now(),
			"TemporalUIBasePath": mod.uiBasePath,
		})
	}

	// Use the table's handler
	handler := nodeHistoryTable.CreateHandler(pageRenderer)
	handler(w, r)
}

// nodeHistoryTableProvider implements htmlutil.DataProvider
type nodeHistoryTableProvider struct {
	mod *Module
}

// dbColumnMap maps table column IDs to database column names.
var dbColumnMap = map[string]string{
	"id":          "id",
	"hostname":    "hostname",
	"event_type":  "event_type",
	"occurred_at": "occurred_at",
	"created_at":  "created_at",
	"breakfix_id": "breakfix_id",
	"cluster_id":  "cluster_id",
}

// excludedTagKeys are tag keys that are not displayed in the table columns.
var excludedTagKeys = []string{"hostname", "cluster"}

// buildConditions translates a TableRequest's filters and sort into QueryConditions.
func buildConditions(req htmlutil.TableRequest) (QueryConditions, error) {
	validFilters := map[string]bool{
		"hostname":    true,
		"event_type":  true,
		"breakfix_id": true,
		"cluster_id":  true,
	}
	var conditions QueryConditions

	for column, value := range req.Filters {
		if value == "" {
			continue
		}
		if strings.HasPrefix(column, "tag_") {
			tagKey := strings.TrimPrefix(column, "tag_")
			if conditions.Tags == nil {
				conditions.Tags = map[string]string{}
			}
			conditions.Tags[tagKey] = value
			continue
		}
		if !validFilters[column] {
			return QueryConditions{}, fmt.Errorf("invalid filter column: %s", column)
		}
		switch column {
		case "event_type":
			conditions.EventTypes = append(conditions.EventTypes, value)
		case "breakfix_id":
			valueInt, _ := strconv.ParseInt(value, 10, 64)
			conditions.BreakfixID = int(valueInt)
		case "hostname":
			var err error
			conditions.HostnameFilter, err = slurmutil.NewNodeListFilter(value)
			if err != nil {
				return QueryConditions{}, err
			}
		case "cluster_id":
			conditions.ClusterID = value
		case "id":
			valueInt, _ := strconv.ParseInt(value, 10, 64)
			conditions.ID = int(valueInt)
		}
	}

	conditions.SortBy = "occurred_at"
	conditions.SortOrder = "DESC"
	if req.SortColumn != "" {
		if dbColumn, ok := dbColumnMap[req.SortColumn]; ok {
			conditions.SortOrder = "ASC"
			if req.SortDir == htmlutil.SortDesc {
				conditions.SortOrder = "DESC"
			}
			conditions.SortBy = dbColumn
		}
	}

	if err := conditions.Validate(); err != nil {
		return QueryConditions{}, err
	}

	return conditions, nil
}

// nodeHistoryToTableRow converts a NodeHistory record into a table row map.
func nodeHistoryToTableRow(entry *NodeHistory) map[string]any {
	row := map[string]any{
		"id":          strconv.Itoa(entry.ID),
		"cluster_id":  entry.ClusterID,
		"hostname":    entry.Hostname,
		"breakfix_id": strconv.Itoa(entry.BreakfixID),
		"event_type":  entry.EventType,
		"occurred_at": entry.OccurredAt,
		"workflow_info": map[string]any{
			"workflow_id": entry.WorkflowID,
			"run_id":      entry.RunID,
		},
		"tags": entry.Tags,
	}
	for k, v := range entry.Tags {
		row["tag_"+strings.ReplaceAll(k, "-", "_")] = v
	}
	return row
}

// GetData fetches and filters node history data based on the provided request
func (p *nodeHistoryTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	conditions, err := buildConditions(req)
	if err != nil {
		return htmlutil.TableData{}, err
	}

	conditions.Limit = req.PageSize
	conditions.Offset = (req.Page - 1) * req.PageSize

	totalCount, nodeHistories, err := p.mod.Query(ctx, conditions)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to query: %w", err)
	}

	tableRows := make([]any, len(nodeHistories))
	for i, entry := range nodeHistories {
		tableRows[i] = nodeHistoryToTableRow(entry)
	}

	return htmlutil.TableData{
		TotalItems: totalCount,
		Rows:       tableRows,
	}, nil
}

// GetGroupedData runs SQL GROUP BY queries instead of fetching all rows for in-memory grouping.
func (p *nodeHistoryTableProvider) GetGroupedData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.GroupedTableData, error) {
	conditions, err := buildConditions(req)
	if err != nil {
		return htmlutil.GroupedTableData{}, err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	groupCol, ok := dbColumnMap[req.GroupBy]
	if !ok {
		return htmlutil.GroupedTableData{}, fmt.Errorf("invalid group-by column: %s", req.GroupBy)
	}

	// Build the WHERE clause from conditions (no LIMIT/ORDER for the grouped count query)
	_, whereClause, _, _, queryArgs := conditions.prepareSQL(tenantUUID)

	groupExpr := groupCol
	if req.GroupByPattern != "" {
		groupExpr = fmt.Sprintf("COALESCE(SUBSTRING(%s FROM @group_pattern), %s)", groupCol, groupCol)
		queryArgs["group_pattern"] = req.GroupByPattern
	}

	// Run group-count and page-data queries in parallel
	var summaries []htmlutil.GroupSummary
	var records []*NodeHistory

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make(chan error, 2)

	// Group counts: SELECT group_expr, COUNT(*) ... GROUP BY group_expr ORDER BY group_expr
	go func() {
		defer wg.Done()
		query := fmt.Sprintf(
			"SELECT %s, COUNT(*) FROM node_history %s GROUP BY %s ORDER BY %s ASC",
			groupExpr, whereClause, groupExpr, groupExpr,
		)
		rows, queryErr := p.mod.pool.Query(ctx, query, queryArgs)
		if queryErr != nil {
			errs <- fmt.Errorf("failed to execute group count query: %w", queryErr)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var gs htmlutil.GroupSummary
			if scanErr := rows.Scan(&gs.Value, &gs.TotalRows); scanErr != nil {
				errs <- fmt.Errorf("failed to scan group summary: %w", scanErr)
				return
			}
			summaries = append(summaries, gs)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			errs <- fmt.Errorf("group count rows error: %w", rowsErr)
		}
	}()

	// Page rows: SELECT * ... ORDER BY group_expr ASC, sort_col dir LIMIT size OFFSET offset
	go func() {
		defer wg.Done()
		sortDir := strings.ToUpper(conditions.SortOrder)
		orderBy := fmt.Sprintf(" ORDER BY %s ASC, %s %s, id %s",
			groupExpr, conditions.SortBy, sortDir, sortDir,
		)
		offset := (req.Page - 1) * req.PageSize
		limitClause := fmt.Sprintf(" LIMIT %d OFFSET %d", req.PageSize, offset)
		query := "SELECT id, created_at, occurred_at, hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id FROM node_history" +
			whereClause + orderBy + limitClause
		rows, queryErr := p.mod.pool.Query(ctx, query, queryArgs)
		if queryErr != nil {
			errs <- fmt.Errorf("failed to execute grouped page query: %w", queryErr)
			return
		}
		records, queryErr = pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[NodeHistory])
		if queryErr != nil {
			errs <- fmt.Errorf("failed to collect grouped page results: %w", queryErr)
		}
	}()

	wg.Wait()
	close(errs)
	if firstErr := <-errs; firstErr != nil {
		return htmlutil.GroupedTableData{}, firstErr
	}

	tableRows := make([]any, len(records))
	for i, entry := range records {
		tableRows[i] = nodeHistoryToTableRow(entry)
	}

	return htmlutil.GroupedTableData{
		GroupSummaries: summaries,
		Rows:           tableRows,
	}, nil
}

// createNodeHistoryTable creates and configures the node history table
func (mod *Module) createNodeHistoryTable(ctx context.Context) (*htmlutil.Table, error) {
	// Create our data provider
	nodeHistoryProvider := &nodeHistoryTableProvider{mod: mod}

	// Get all known event types
	states, err := mod.DistinctEventTypes(ctx)
	if err != nil {
		return nil, err
	}

	// Get all distinct tag keys to build hidden tag columns
	tagKeys, err := mod.DistinctTagKeys(ctx)
	if err != nil {
		return nil, err
	}

	// Create field formatters for custom rendering
	fieldFormatters := map[string]htmlutil.FieldFormatter{
		"event_type": func(value any) template.HTML {
			val, ok := value.(string)
			if !ok || val == "" {
				return ""
			}
			return FormatEventTypeBadge(val)
		},
		"occurred_at": func(value any) template.HTML {
			val, ok := value.(time.Time)
			if !ok || val.IsZero() {
				return ""
			}

			return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s">`, val.Format(time.RFC3339Nano)))
		},
		"breakfix_id": func(value any) template.HTML {
			if value == "0" || value == 0 || value == nil {
				return template.HTML("")
			}
			return template.HTML(html.EscapeString(fmt.Sprintf("%v", value)))
		},
		"cluster_id": func(value any) template.HTML {
			val, ok := value.(string)
			if !ok || val == "" {
				return ""
			}
			return template.HTML(html.EscapeString(val))
		},
		"id": func(value any) template.HTML {
			return template.HTML(fmt.Sprintf(`<span class="text-xs text-gray-600 dark:text-gray-400">%v</span>`, value))
		},
	}

	// Define the possible event types for the dropdown
	eventTypeOptions := map[string]string{}
	for _, s := range states {
		eventTypeOptions[s] = s
	}
	// Create sub-row formatter for tags, excluding tags that are already shown in columns
	subRowFormatter := CreateTagsSubRowFormatterWithExclusions(mod.ticketPrefixURLMap, excludedTagKeys)

	columns := []htmlutil.Column{
		{
			ID:         "id",
			Header:     "ID",
			Field:      "id",
			Sortable:   true,
			Filterable: false,
			Width:      "120px",
		},
		{
			ID:                                   "hostname",
			Header:                               "Hostname",
			Field:                                "hostname",
			Sortable:                             false,
			Filterable:                           true,
			FilterType:                           "text",
			FilterDescription:                    slurmutil.NodeListFilterDescription,
			Width:                                "180px",
			ShowInlineFilterButton:               true,
			ShowCopyButtonWithFullContentTooltip: true,
			Href: func(row any) string {
				if m, ok := row.(map[string]any); ok {
					if hostname, ok := m["hostname"].(string); ok && hostname != "" {
						return "/monitor/node?nodeId=" + hostname
					}
				}
				return ""
			},
		},
		{
			ID:         "occurred_at",
			Header:     "Occurred At",
			Field:      "occurred_at",
			Sortable:   true,
			Filterable: false,
			Width:      htmlutil.TimestampColumnWidth,
		},
		{
			ID:                     "breakfix_id",
			Header:                 "Breakfix ID",
			Field:                  "breakfix_id",
			Sortable:               true,
			Filterable:             true,
			ShowInlineFilterButton: true,
			Width:                  "160px",
		},
		{
			ID:          "event_type",
			Header:      "State",
			Field:       "event_type",
			Sortable:    false,
			Filterable:  true,
			FilterType:  "select",
			EnumOptions: eventTypeOptions,
			Groupable:   true,
			Width:       htmlutil.EventTypeColumnWidth,
		},
		{
			ID:                     "cluster_id",
			Header:                 "Cluster ID",
			Field:                  "cluster_id",
			Sortable:               false,
			Filterable:             true,
			FilterType:             "text",
			Groupable:              true,
			ShowInlineFilterButton: true,
			Width:                  "minmax(180px, 1fr)",
		},
	}
	for _, key := range tagKeys {
		if slices.Contains(excludedTagKeys, key) || dbColumnMap[key] != "" {
			continue
		}
		columns = append(columns, htmlutil.Column{
			ID:                                   "tag_" + strings.ReplaceAll(key, "-", "_"),
			Header:                               "Tag: " + strings.Title(strings.ReplaceAll(key, "_", " ")),
			Field:                                "tag_" + key,
			Width:                                "160px",
			ShowCopyButtonWithFullContentTooltip: key != "ticket" && key != "status",
			HiddenByDefault:                      true,
			Filterable:                           true,
			FilterType:                           "text",
		})
	}

	// Create our table
	table, err := htmlutil.NewTable(
		htmlutil.TableOptions{
			ID:               "node-history",
			ResizableColumns: true,
			BasePath:         "/history",
			PageSizes:        []int{25, 50, 100, 250},
			FieldFormatters:  fieldFormatters,
			SubRowFormatter:  subRowFormatter,
			SubRowAccordion: &htmlutil.SubRowAccordion{
				Enabled: true,
				IDField: "id",
			},
			Columns: columns,
			RowActions: []htmlutil.RowAction{
				htmlutil.NewRowAction(htmlutil.Timeline(htmlutil.ExtractNestedWorkflowIDs("workflow_info"))),
				htmlutil.NewRowAction(htmlutil.TemporalWorkflow(htmlutil.AuthorizedTemporalUIBaseURL(ctx), htmlutil.ExtractNestedWorkflowIDs("workflow_info"))),
			},
			RowContextMenuActions: []htmlutil.RowAction{
				htmlutil.NewRowAction(htmlutil.Debug(htmlutil.ExtractNestedWorkflowIDs("workflow_info"))),
			},
			DefaultSort: &htmlutil.SortOption{
				Column:    "occurred_at",
				Direction: htmlutil.SortDesc,
			},
			ExportFormats: []htmlutil.ExportFormat{
				{
					Format: "CSV",
					Options: []htmlutil.ExportOption{
						{Label: "Filtered", URL: "#"},
						{Label: "Full", URL: "/history?format=csv"},
					},
				},
			},
		},
		nodeHistoryProvider,
	)

	return table, err
}

// EventTypeInfo holds event type metadata for templates.
type EventTypeInfo struct {
	Name           string
	Color          string
	DefaultChecked bool
}

// AllEventTypes is the ordered list of all event types for UI display.
var AllEventTypes = []string{
	ENTERED_BREAKFIX,
	DIAGNOSED,
	ASSIGNED_TO_ENGINEER,
	ASSIGNED_TO_PROVIDER,
	ASSIGNED_TO_OPERATOR,
	AUTOMATED_REMEDIATION,
	VALIDATION,
	REPAIR,
	QUARANTINE,
	EXITED_BREAKFIX,
	SCREENTEST,
	ROUTED_TO_POOR_PERFORMERS,
	SLOW_NODES_TESTING,
	SLOW_NODES_RELEASED,
	SLOW_NODES_TEST_FAILED,
	SLOW_NODES_TEST_DISCARDED,
	SLOW_NODES_REVIEW_PENDING,
	SEEN,
	UNSEEN,
	GPURTM_FAILURE_PREDICTED,
}

// GetEventTypeBadgeColor returns the nve-badge color attribute value for an event type.
// These colors align with the Elements visualization categorical palette.
func GetEventTypeBadgeColor(eventType string) string {
	switch eventType {
	case ENTERED_BREAKFIX:
		return "yellow-amber"
	case DIAGNOSED:
		return "purple-violet"
	case AUTOMATED_REMEDIATION:
		return "purple-lavender"
	case VALIDATION:
		return "lime-pear"
	case REPAIR:
		return "yellow-nova"
	case ASSIGNED_TO_ENGINEER:
		return "pink-rose"
	case ASSIGNED_TO_OPERATOR:
		return "blue-cobalt"
	case ASSIGNED_TO_PROVIDER:
		return "teal-cyan"
	case EXITED_BREAKFIX:
		return "green-grass"
	case QUARANTINE:
		return "pink-magenta"
	case SCREENTEST:
		return "gray-slate"
	case SEEN:
		return "teal-seafoam"
	case UNSEEN:
		return "orange-pumpkin"
	case GPURTM_FAILURE_PREDICTED:
		return "red"
	case ROUTED_TO_POOR_PERFORMERS:
		return "purple-plum"
	case SLOW_NODES_TESTING:
		return "blue-indigo"
	case SLOW_NODES_RELEASED:
		return "green-jade"
	case SLOW_NODES_TEST_FAILED:
		return "red-tomato"
	case SLOW_NODES_TEST_DISCARDED:
		return "gray-denim"
	case SLOW_NODES_REVIEW_PENDING:
		return "blue-sky"
	default:
		return "gray-slate"
	}
}

// GetEventTypeInfoList returns event type info for template rendering.
func GetEventTypeInfoList() []EventTypeInfo {
	defaultChecked := map[string]bool{
		ENTERED_BREAKFIX: true,
		EXITED_BREAKFIX:  true,
	}

	result := make([]EventTypeInfo, len(AllEventTypes))
	for i, et := range AllEventTypes {
		result[i] = EventTypeInfo{
			Name:           et,
			Color:          GetEventTypeBadgeColor(et),
			DefaultChecked: defaultChecked[et],
		}
	}
	return result
}

// FormatEventTypeBadge formats an event type as an nve-badge element.
func FormatEventTypeBadge(eventType string) template.HTML {
	if eventType == "" {
		return template.HTML(`<span nve-text="body sm muted">N/A</span>`)
	}
	badgeColor := GetEventTypeBadgeColor(eventType)
	return template.HTML(fmt.Sprintf(`<nve-badge color="%s">%s</nve-badge>`, badgeColor, html.EscapeString(eventType)))
}

// uiAnalytics renders the analytics dashboard page.
func (mod *Module) uiAnalytics(w http.ResponseWriter, r *http.Request) {
	templateData := htmlutil.MapPage{
		"Title":              "Break/Fix Analytics",
		"APIBasePath":        "", // Empty for relative paths
		"TemporalUIBasePath": mod.uiBasePath,
		"EventTypes":         GetEventTypeInfoList(),
	}

	// Render the analytics page
	output, err := htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/node_history_analytics.html", templateData)
	if err != nil {
		mod.logger.Error("failed to render analytics template", "error", err)
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(output)
}

// CreateTagsSubRowFormatter creates a sub-row formatter for displaying tags using nve-badge elements.
// This is used by both the history events table and the node page history table.
func CreateTagsSubRowFormatter(ticketMap map[string]TicketSettings) htmlutil.SubRowFormatter {
	return CreateTagsSubRowFormatterWithExclusions(ticketMap, nil)
}

// CreateTagsSubRowFormatterWithExclusions creates a sub-row formatter that excludes specified tag keys.
// Use this when certain tags are already displayed in table columns and would be redundant.
func CreateTagsSubRowFormatterWithExclusions(ticketMap map[string]TicketSettings, excludeKeys []string) htmlutil.SubRowFormatter {
	// Build a set of excluded keys for fast lookup
	excludeSet := make(map[string]bool)
	for _, key := range excludeKeys {
		excludeSet[key] = true
	}

	return func(row any) template.HTML {
		rowMap, ok := row.(map[string]any)
		if !ok {
			return ""
		}
		tagsMap, ok := rowMap["tags"].(map[string]string)
		if !ok || len(tagsMap) == 0 {
			return ""
		}
		keys := []string{}
		for key := range tagsMap {
			// Skip excluded keys
			if excludeSet[key] {
				continue
			}
			keys = append(keys, key)
		}
		// If all keys were excluded, return empty
		if len(keys) == 0 {
			return ""
		}
		sort.Strings(keys)
		var tags []string
		var copyPairs []string
		for _, key := range keys {
			val := tagsMap[key]
			escapedKey := html.EscapeString(key)
			escapedVal := html.EscapeString(val)
			tagContent := fmt.Sprintf("%s: %s", escapedKey, escapedVal)
			copyPairs = append(copyPairs, tagContent)

			// Style for truncating long tag content
			tagStyle := `style="max-width: 400px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap"`

			// Check if this is a ticket tag and if it matches any configured ticket prefix
			if key == "ticket" {
				parts := strings.Split(val, "-")
				if len(parts) > 0 {
					prefix := parts[0]
					if settings, ok := ticketMap[prefix]; ok && TicketURL(settings.BaseURL, val) != "" {
						// Wrap nve-badge in anchor for clickable ticket links
						tags = append(tags, fmt.Sprintf(`<a href="%s" target="_blank" style="text-decoration: none;"><nve-badge color="purple-plum" %s title="%s">%s</nve-badge></a>`,
							html.EscapeString(TicketURL(settings.BaseURL, val)), tagStyle, tagContent, tagContent))
						continue
					}
				}
			}
			tags = append(tags, fmt.Sprintf(`<nve-badge color="purple-plum" %s title="%s">%s</nve-badge>`,
				tagStyle, tagContent, tagContent))
		}
		copyValue := strings.Join(copyPairs, ", ")
		return template.HTML(`<div style="margin-top: -3px; display: flex; align-items: center; gap: 2px"><span>Tags:</span><nve-copy-button container="flat" size="sm" onclick="maestro.copyToClipboard(this.getAttribute('value'), { tooltipTrigger: this })" value="` + copyValue + `" aria-label="Copy all tags"></nve-copy-button></div><div style="flex: 1; min-width: 0; display: flex; flex-wrap: wrap; gap: 4px">` + strings.Join(tags, " ") + `</div>`)
	}
}
