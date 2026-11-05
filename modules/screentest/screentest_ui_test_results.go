// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

/*
 * This file contains the UI endpoint for the test results page.
 * Route: GET /screen-test/test-results
 */

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// dateFormat is the date layout used for custom date range filters (YYYY-MM-DD).
const dateFormat = "2006-01-02"

// testResultsTableProvider implements the htmlutil.DataProvider interface for the test results table.
type testResultsTableProvider struct {
	module *Module
}

// GetData fetches data for the test results table.
func (p *testResultsTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	if err := req.ValidateRegexFilters(results.ColHostname, results.ColTestName, results.ColRunID); err != nil {
		return htmlutil.TableData{}, err
	}

	fromTime, toTime, err := parseTimeRangeFilters(req.Filters)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("invalid time filter: %w", err)
	}

	// Empty statusFilter means "show all statuses" — either no param was sent
	// (e.g. user deselected all multi-select options) or the single-select "All"
	// option (value="") was chosen. "ALL" is a backward-compatible alias.
	statusFilter := req.Filters[results.ColHostStatus]
	if strings.EqualFold(statusFilter, "ALL") {
		statusFilter = ""
	}

	var tagsFilter []string
	if tagStr := req.Filters[results.ColTags]; tagStr != "" {
		for _, t := range strings.Split(tagStr, ",") {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				tagsFilter = append(tagsFilter, trimmed)
			}
		}
	}

	opts := results.GetTestsOptions{
		StatusFilter:   statusFilter,
		HostnameFilter: req.Filters[results.ColHostname],
		TestNameFilter: req.Filters[results.ColTestName],
		RunIDFilter:    strings.ToLower(req.Filters[results.ColRunID]),
		TagsFilter:     tagsFilter,
		FromTime:       fromTime,
		ToTime:         toTime,
		SortColumn:     req.SortColumn,
		SortDir:        string(req.SortDir),
		Page:           req.Page,
		PageSize:       req.PageSize,
	}

	result, err := p.module.resultsStore.GetTests(ctx, opts)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get test results: %w", err)
	}

	rows := make([]any, len(result.Rows))
	for i, row := range result.Rows {
		testName := row.TestName
		if row.TestStep != nil && *row.TestStep != "" {
			testName = fmt.Sprintf("%s / %s", row.TestName, *row.TestStep)
		}

		// workflow_id may be nil for child workflow runs (post-migration 075)
		workflowID := ""
		if row.WorkflowID != nil {
			workflowID = *row.WorkflowID
		}

		rows[i] = map[string]any{
			results.ColTestTimestamp: row.TestTimestamp,
			results.ColHostname:      row.Hostname,
			results.ColTestName:      testName,
			results.ColPhaseName:     row.PhaseName,
			results.ColHostStatus:    row.HostStatus,
			results.ColResultStatus:  row.ResultStatus,
			results.ColRunID:         row.RunID,
			"workflow_id":            workflowID,
			results.ColTags:          row.Tags,
			"result_id":              row.ResultID,
			results.ColOverridden:    row.Overridden,
		}
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: result.TotalCount,
	}, nil
}

// parseTimeRangeFilters extracts from/to times from the test_timestamp filter parameter.
// Supports:
//   - Relative date values: "7d", "14d", "30d", "90d"
//   - Custom date range: "YYYY-MM-DD_YYYY-MM-DD" (encoded by time-range-picker)
//
// Returns zero time.Time values when no filter is provided, signaling "no time
// bound" to the data store. This follows the enterprise UX standard: no filter
// applied means show all data (paginated).
// Returns an error for non-empty values that cannot be parsed.
func parseTimeRangeFilters(filters map[string]string) (fromTime, toTime time.Time, err error) {
	filterValue := filters[results.ColTestTimestamp]
	if filterValue == "" {
		return
	}

	now := time.Now()

	if days := parseRelativeDays(filterValue); days > 0 {
		return now.AddDate(0, 0, -days), now, nil
	}

	if parts := strings.SplitN(filterValue, "_", 2); len(parts) == 2 {
		from, fromErr := time.Parse(dateFormat, parts[0])
		to, toErr := time.Parse(dateFormat, parts[1])
		if fromErr == nil && toErr == nil {
			return from, to.Add(24*time.Hour - time.Second), nil
		}
	}

	return time.Time{}, time.Time{}, fmt.Errorf("unrecognised time filter value: %q", filterValue)
}

// parseRelativeDays parses a relative day string like "7d", "14d", "30d", "90d"
// and returns the number of days. Returns 0 if the format is invalid.
func parseRelativeDays(s string) int {
	if len(s) < 2 || s[len(s)-1] != 'd' {
		return 0
	}
	daysStr := s[:len(s)-1]
	days := 0
	for _, c := range daysStr {
		if c < '0' || c > '9' {
			return 0
		}
		days = days*10 + int(c-'0')
	}
	return days
}

// createTestResultsTable creates the htmlutil.Table for the test results page.
func (m *Module) createTestResultsTable() (*htmlutil.Table, error) {
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:       "screentest-test-results-table",
		BasePath: "/screen-test/test-results",
		Columns: []htmlutil.Column{
			{
				ID:                 results.ColTestTimestamp,
				Header:             "Timestamp",
				Field:              results.ColTestTimestamp,
				Sortable:           true,
				Filterable:         true,
				FilterType:         "select",
				Width:              htmlutil.TimestampColumnWidth,
				QuickFilter:        true,
				QuickFilterTooltip: "Filter by time range",
				QuickFilterOptions: []htmlutil.QuickFilterOpt{
					{Label: "Last 7 days", FilterValue: "7d"},
					{Label: "Last 14 days", FilterValue: "14d"},
					{Label: "Last 30 days", FilterValue: "30d"},
					{Label: "Last 90 days", FilterValue: "90d"},
				},
			},
			{
				ID:                                   results.ColHostname,
				Header:                               "Hostname",
				Field:                                results.ColHostname,
				Sortable:                             true,
				Filterable:                           true,
				FilterType:                           "text",
				FilterDescription:                    htmlutil.RegexFilterDescription,
				ShowInlineFilterButton:               true,
				ShowCopyButtonWithFullContentTooltip: true,
				Href: func(row any) string {
					if rowMap, ok := row.(map[string]any); ok {
						if hostname, ok := rowMap["hostname"].(string); ok && hostname != "" {
							// Screen test results store FQDNs (e.g. "node-001.example.com"),
							// but the screen-test/node page is keyed by short hostname.
							return "/screen-test/node/" + url.PathEscape(shortHostname(hostname))
						}
					}
					return ""
				},
			},
			{
				ID:       results.ColPhaseName,
				Header:   "Phase Name",
				Field:    results.ColPhaseName,
				Sortable: true,
			},
			{
				ID:                                   results.ColTestName,
				Header:                               "Test Name",
				Field:                                results.ColTestName,
				Sortable:                             true,
				Filterable:                           true,
				FilterType:                           "text",
				FilterDescription:                    htmlutil.RegexFilterDescription,
				ShowInlineFilterButton:               true,
				ShowCopyButtonWithFullContentTooltip: true,
			},
			{
				ID:                results.ColHostStatus,
				Header:            "Status",
				Field:             results.ColHostStatus,
				Sortable:          true,
				Filterable:        true,
				FilterType:        "select",
				EnumOptions:       HostStatusFilterOptions,
				MultiSelectFilter: true,
				Width:             "140px",
			},
			{
				ID:                     results.ColRunID,
				Header:                 "Screen Test Run",
				Field:                  results.ColRunID,
				Sortable:               true,
				Filterable:             true,
				FilterType:             "text",
				FilterDescription:      htmlutil.RegexFilterDescription,
				ShowInlineFilterButton: true,
				Href: func(row any) string {
					if rowMap, ok := row.(map[string]any); ok {
						// workflow_id may be empty for child workflow runs (post-migration 075)
						if wfID, ok := rowMap["workflow_id"].(string); ok && wfID != "" {
							return fmt.Sprintf("/screen-test/status/%s", wfID)
						}
					}
					return ""
				},
				ShowCopyButtonWithFullContentTooltip: true,
			},
			{
				ID:     results.ColOverridden,
				Header: "Override",
				Field:  results.ColOverridden,
				Width:  "90px",
			},
			{
				ID:                results.ColTags,
				Header:            "Tags",
				Field:             results.ColTags,
				Sortable:          false,
				Filterable:        true,
				FilterType:        "text",
				FilterDescription: "Comma-separated tags",
				WrapContent:       true,
			},
		},
		DefaultSort: &htmlutil.SortOption{
			Column:    results.ColTestTimestamp,
			Direction: htmlutil.SortDesc,
		},
		RowClassFormatter: func(row any, _ []any) string {
			if rowMap, ok := row.(map[string]any); ok {
				if overridden, ok := rowMap["overridden"].(bool); ok && overridden {
					return "overridden-row"
				}
			}
			return ""
		},
		MultiSelect: &htmlutil.MultiSelectConfig{
			Enabled:        true,
			IDField:        "result_id",
			RowStatusField: results.ColResultStatus,
			BulkActions: []htmlutil.BulkAction{
				{
					ID:      "mark-transient",
					Label:   "Mark Transient",
					OnClick: template.JS(`showOverrideModal('transient_failure', selectedRows)`),
					Tooltip: "Mark selected results as transient failures",
				},
				{
					ID:      "mark-false-positive",
					Label:   "Mark False Positive",
					OnClick: template.JS(`showOverrideModal('infrastructure_error', selectedRows)`),
					Tooltip: "Mark selected results as false positives",
				},
			},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			results.ColTestTimestamp: func(value any) template.HTML {
				if t, ok := value.(time.Time); ok {
					return template.HTML(fmt.Sprintf(
						`<time-renderer timestamp="%s"></time-renderer>`,
						t.Format(time.RFC3339),
					))
				}
				return template.HTML("-")
			},
			results.ColHostname: func(value any) template.HTML {
				if hostname, ok := value.(string); ok && hostname != "" {
					return template.HTML(template.HTMLEscapeString(hostname))
				}
				return template.HTML("-")
			},
			results.ColHostStatus: func(value any) template.HTML {
				if status, ok := value.(string); ok {
					badgeStatus := HostStatusToBadgeStatus(HostStatus(status))
					return template.HTML(fmt.Sprintf(
						`<nve-badge status="%s">%s</nve-badge>`,
						badgeStatus, template.HTMLEscapeString(status),
					))
				}
				return template.HTML("-")
			},
			results.ColOverridden: func(value any) template.HTML {
				if overridden, ok := value.(bool); ok && overridden {
					return template.HTML(`<nve-badge size="sm" color="yellow-green">Overridden</nve-badge>`)
				}
				return template.HTML("")
			},
			results.ColTags: func(value any) template.HTML {
				if tags, ok := value.([]string); ok && len(tags) > 0 {
					var tagEls []string
					for _, tag := range tags {
						tagEls = append(tagEls, fmt.Sprintf(
							`<nve-badge color="purple-plum">%s</nve-badge>`,
							template.HTMLEscapeString(tag),
						))
					}
					return template.HTML(strings.Join(tagEls, " "))
				}
				return template.HTML("<span class=\"muted\">—</span>")
			},
		},
	}, &testResultsTableProvider{module: m})
}

// handleTestResults displays the test results table.
func (m *Module) handleTestResults(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	table, err := m.createTestResultsTable()
	if err != nil {
		m.logger.ErrorContext(ctx, "failed to create test results table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create test results table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		timeFilter := r.URL.Query().Get("filter_test_timestamp")

		data := htmlutil.MapPage{
			"Title":      "Test Results",
			"Table":      tableHTML,
			"TimeFilter": timeFilter,
		}
		return htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/screen_test_test_results.html", data)
	}

	table.CreateHandler(pageRenderer)(w, r)
}
