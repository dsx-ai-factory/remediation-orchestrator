// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

const naDisplay = "N/A"

// context key for single-node table row offset (for # column); set by handler, read by provider.
type singleNodeRowOffsetKey struct{}

// withSingleNodeRowOffset returns a context with the row offset for the single-node table # column.
func withSingleNodeRowOffset(ctx context.Context, offset int) context.Context {
	return context.WithValue(ctx, singleNodeRowOffsetKey{}, offset)
}

func getSingleNodeRowOffset(ctx context.Context) int {
	if v := ctx.Value(singleNodeRowOffsetKey{}); v != nil {
		if n, ok := v.(int); ok {
			return n
		}
	}
	return 0
}

// na returns naDisplay for nil or empty string, otherwise the string as-is.
func na(s string) string {
	if strings.TrimSpace(s) == "" {
		return naDisplay
	}
	return s
}

// resultStatusBadge holds the nve-badge status attribute and label for a result status.
type resultStatusBadge struct {
	BadgeStatus string // nve-badge status attribute; empty means omit (e.g. unknown)
	Label       string
}

func resultStatusToBadge(status string) resultStatusBadge {
	switch status {
	case results.StatusPassed:
		return resultStatusBadge{BadgeStatus: "finished", Label: "Pass"}
	case results.StatusFailed:
		return resultStatusBadge{BadgeStatus: "failed", Label: "Fail"}
	case results.StatusSkipped:
		return resultStatusBadge{BadgeStatus: "ignored", Label: "Skip"}
	case results.StatusErrored:
		return resultStatusBadge{BadgeStatus: "failed", Label: "Error"}
	case results.StatusCancelled:
		return resultStatusBadge{BadgeStatus: "stopping", Label: "Cancel"}
	case results.StatusUnknown:
		return resultStatusBadge{BadgeStatus: "unknown", Label: "Unknown"}
	default:
		return resultStatusBadge{Label: status}
	}
}

// formatDuration returns the duration between start and end, or naDisplay if either is nil.
func formatDuration(start, end *time.Time) string {
	if start == nil || end == nil {
		return naDisplay
	}
	d := end.Sub(*start)
	if d < 0 {
		return naDisplay
	}
	return d.Round(time.Second).String()
}

// formatOneMetric returns display strings for test value and delta for a single metric, or naDisplay when missing.
// Uses value_type to decide which value to show: string metrics use only value_text; number/boolean may fall back to value_numeric.
func formatOneMetric(m *results.ScreentestMetric) (testValue, delta string) {
	if m == nil {
		return naDisplay, naDisplay
	}
	var val string
	if m.ValueType == "string" {
		val = m.ValueText
	} else {
		// number, boolean, or legacy/unset: use value_text with fallback to value_numeric
		val = m.ValueText
		if val == "" && m.ValueNumeric != nil {
			val = fmt.Sprintf("%v", *m.ValueNumeric)
		}
	}
	if val != "" && m.Unit != nil && *m.Unit != "" {
		val = val + " " + *m.Unit
	}
	if val == "" {
		val = naDisplay
	}
	d := naDisplay
	if m.ValueDelta != nil {
		d = fmt.Sprintf("%v", *m.ValueDelta)
	}
	return val, d
}

// formatNAFloat returns the float as string, or naDisplay if nil.
func formatNAFloat(v *float64) string {
	if v == nil {
		return naDisplay
	}
	return fmt.Sprintf("%v", *v)
}

// singleNodeData is serialized to JSON and stored in row _subRow_data for the details panel.
type singleNodeData struct {
	Hostname  string                 `json:"hostname"`
	TestName  string                 `json:"testName"`
	Status    string                 `json:"status"`
	Duration  string                 `json:"duration"`
	StartTime string                 `json:"startTime"`
	EndTime   string                 `json:"endTime"`
	Failures  []singleNodeFailureRow `json:"failures"`
	Metrics   []singleNodeMetricRow  `json:"metrics"`
}

type singleNodeFailureRow struct {
	TestStep        string `json:"testStep"`
	FailureCategory string `json:"failureCategory"`
	FailureSeverity string `json:"failureSeverity"`
	FailureReason   string `json:"failureReason"`
	LikelyRootCause string `json:"likelyRootCause"`
	ErrorMessage    string `json:"errorMessage"`
	// PRISM provenance (from screentest_failure_classifications, when present).
	ClassifierSource string `json:"classifierSource"` // "regex" | "agent"
	ShadowVerdict    string `json:"shadowVerdict"`    // shadow agent's category, if it ran
	PrismReasoning   string `json:"prismReasoning"`   // agent evidence, or shadow reasoning
}

type singleNodeMetricRow struct {
	Name          string `json:"name"`
	ValueWithUnit string `json:"valueWithUnit"`
	ThresholdMin  string `json:"thresholdMin"`
	ThresholdMax  string `json:"thresholdMax"`
	Delta         string `json:"delta"`
	Passed        string `json:"passed"`
	ExpectedValue string `json:"expectedValue"`
}

func buildNodeData(r *results.ScreenTestResultReport, classByID map[int64]*results.FailureClassification) singleNodeData {
	startStr := naDisplay
	if r.StartTime != nil {
		startStr = r.StartTime.Format(time.RFC3339)
	}
	endStr := naDisplay
	if r.EndTime != nil {
		endStr = r.EndTime.Format(time.RFC3339)
	}
	failures := make([]singleNodeFailureRow, 0, len(r.Failures))
	for _, f := range r.Failures {
		row := singleNodeFailureRow{
			TestStep:         naDisplay,
			FailureCategory:  naDisplay,
			FailureSeverity:  naDisplay,
			FailureReason:    naDisplay,
			LikelyRootCause:  naDisplay,
			ErrorMessage:     naDisplay,
			ClassifierSource: naDisplay,
			ShadowVerdict:    naDisplay,
			PrismReasoning:   naDisplay,
		}

		// validate failures data
		if f.TestStep != nil && strings.TrimSpace(*f.TestStep) != "" {
			row.TestStep = *f.TestStep
		}
		if strings.TrimSpace(f.ErrorMessage) != "" {
			row.ErrorMessage = f.ErrorMessage
		}
		if f.NormalizedReason != nil && strings.TrimSpace(*f.NormalizedReason) != "" {
			row.FailureReason = *f.NormalizedReason
		}
		if f.FailureCategory != nil && strings.TrimSpace(*f.FailureCategory) != "" {
			row.FailureCategory = *f.FailureCategory
		}
		if f.FailureSeverity != nil && strings.TrimSpace(*f.FailureSeverity) != "" {
			row.FailureSeverity = *f.FailureSeverity
		}
		if f.LikelyRootCause != nil && strings.TrimSpace(*f.LikelyRootCause) != "" {
			row.LikelyRootCause = *f.LikelyRootCause
		}
		// PRISM provenance: when the failure has a classification row, surface how it
		// was classified (regex/agent), the shadow agent's verdict, and the reasoning
		// so a human can review PRISM's output. Absent row = pending; leaves naDisplay.
		if c := classByID[f.ID]; c != nil {
			if c.Source != nil && strings.TrimSpace(*c.Source) != "" {
				row.ClassifierSource = *c.Source
			}
			if c.ShadowAgentCategory != nil && strings.TrimSpace(*c.ShadowAgentCategory) != "" {
				row.ShadowVerdict = *c.ShadowAgentCategory
			}
			if c.Description != nil && strings.TrimSpace(*c.Description) != "" {
				row.PrismReasoning = *c.Description
			} else if c.ShadowAgentReasoning != nil && strings.TrimSpace(*c.ShadowAgentReasoning) != "" {
				row.PrismReasoning = *c.ShadowAgentReasoning
			}
		}
		failures = append(failures, row)
	}
	metrics := make([]singleNodeMetricRow, 0, len(r.Metrics))
	for _, m := range r.Metrics {
		val, delta := formatOneMetric(m)
		passed := naDisplay
		if m.Passed != nil {
			// This is the metric'status, not the test status
			// It can be naDisplay for informational metrics
			if *m.Passed {
				passed = "True"
			} else {
				passed = "False"
			}
		}
		metrics = append(metrics, singleNodeMetricRow{
			Name:          na(m.MetricName),
			ValueWithUnit: val,
			ThresholdMin:  formatNAFloat(m.ThresholdMin),
			ThresholdMax:  formatNAFloat(m.ThresholdMax),
			Delta:         delta,
			Passed:        passed,
			ExpectedValue: formatNAFloat(m.ExpectedValue),
		})
	}
	return singleNodeData{
		Hostname:  na(r.Hostname),
		TestName:  na(r.TestName),
		Status:    na(r.Status),
		Duration:  formatDuration(r.StartTime, r.EndTime),
		StartTime: startStr,
		EndTime:   endStr,
		Failures:  failures,
		Metrics:   metrics,
	}
}

// SafeTableID returns an ID safe for use in HTML ids and CSS selectors (letters, digits,
// underscore, hyphen only per segment). Replaces characters such as . : # [ ] / with '-'.
// Avoids htmx:targetError.
func SafeTableID(workflowID, hostname string) string {
	return fmt.Sprintf("single-node-test-details-%s-%s",
		htmlutil.SanitizeIDSegment(workflowID),
		htmlutil.SanitizeIDSegment(hostname))
}

// singleNodeTestDetailsProvider gets workflowID and hostname from the handler when the table
// is created (e.g. from the route /screen-test/report/{workflowID}/{hostname}), so GetData
// does not rely on request filters for scope.
type singleNodeTestDetailsProvider struct {
	resultsStore        ResultsStoreProvider
	classificationStore *FailureClassificationStore
	workflowID          string
	hostname            string
}

func (s *singleNodeTestDetailsProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	if err := req.ValidateRegexFilters(results.ColTestName); err != nil {
		return htmlutil.TableData{}, err
	}

	opts := &results.GetScreenTestReportsOptions{
		Hostname:   s.hostname,
		WorkflowID: s.workflowID,
		PageSize:   req.PageSize,
		Cursor:     req.NextToken,
		SortColumn: results.TestReportSortColumn(req.SortColumn),
		SortDir:    string(req.SortDir),
		Page:       req.Page,
		Filters:    req.Filters,
		TestType:   []string{results.TestTypeSNST},
	}

	result, err := s.resultsStore.GetScreenTestReports(ctx, opts)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get screen test reports: %w", err)
	}

	// Batch-read PRISM classifications for every failure across the loaded reports
	// so the subrow can surface how each failure was classified (source, shadow
	// verdict, reasoning) without an N+1 query per failure.
	var failureIDs []int64
	for _, r := range result.Reports {
		for _, f := range r.Failures {
			failureIDs = append(failureIDs, f.ID)
		}
	}
	classByID, err := s.classificationStore.GetClassificationsByFailureIDs(ctx, failureIDs)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get classifications: %w", err)
	}

	rowOffset := getSingleNodeRowOffset(ctx)
	var rows []any
	rowNum := rowOffset // index column to make sure all tests are loaded for the node
	for _, r := range result.Reports {
		rowNum++
		startVal := any(r.StartTime)
		if r.StartTime == nil {
			startVal = naDisplay
		}
		endVal := any(r.EndTime)
		if r.EndTime == nil {
			endVal = naDisplay
		}
		rowMap := map[string]any{
			"id":                 r.ID,
			results.ColRowNumber: rowNum,
			results.ColStatus:    na(r.Status),
			results.ColTestName:  na(r.TestName),
			results.ColHostname:  na(r.Hostname),
			results.ColStartTime: startVal,
			results.ColEndTime:   endVal,
			results.ColDuration:  formatDuration(r.StartTime, r.EndTime),
			"_subRow":            buildNodeData(r, classByID),
		}
		rows = append(rows, rowMap)
	}

	return htmlutil.TableData{
		Rows:          rows,
		TotalItems:    len(rows),
		NextPageToken: result.NextCursor,
	}, nil
}

func (m *Module) createSingleNodeTestDetailsTable(workflowID, hostname string) (*htmlutil.Table, error) {
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:       SafeTableID(workflowID, hostname),
		Name:     "screen-test-single-node-test-details",
		Title:    hostname,
		BasePath: fmt.Sprintf("/screen-test/report/%s/%s", workflowID, hostname),
		Columns: []htmlutil.Column{
			{
				ID:     results.ColRowNumber,
				Header: "#",
				Field:  results.ColRowNumber,
				Width:  "7ch",
			},
			{
				ID:                     results.ColTestName,
				Header:                 "Test Name",
				Field:                  results.ColTestName,
				Filterable:             true,
				FilterType:             "text",
				WrapContent:            true,
				ShowInlineFilterButton: true,
			},
			{
				ID:                results.ColStatus,
				Header:            "Test Status",
				Field:             results.ColStatus,
				Filterable:        true,
				FilterType:        "select",
				MultiSelectFilter: true,
				EnumOptions: map[string]string{
					results.StatusPassed:    "Passed",
					results.StatusFailed:    "Failed",
					results.StatusSkipped:   "Skipped",
					results.StatusErrored:   "Errored",
					results.StatusCancelled: "Cancelled",
					results.StatusUnknown:   "Unknown",
				},
			},
			{
				ID:     results.ColDuration,
				Header: "Duration",
				Field:  results.ColDuration,
			},
			{
				ID:       results.ColStartTime,
				Header:   "Start Time",
				Field:    results.ColStartTime,
				Sortable: true,
			},
			{
				ID:       results.ColEndTime,
				Header:   "End Time",
				Field:    results.ColEndTime,
				Sortable: true,
			},
		},
		DefaultSort: &htmlutil.SortOption{
			Column:    results.ColStartTime,
			Direction: htmlutil.SortDesc,
		},
		CursorPagination: true,
		NextTokenParam:   "cursor",
		InfiniteScroll:   true,
		ExportFormats: []htmlutil.ExportFormat{
			{
				Format: "CSV",
				Options: []htmlutil.ExportOption{
					{Label: "Filtered", URL: "#"},
					{Label: "Full", URL: fmt.Sprintf("/screen-test/report/%s/%s?format=csv", url.PathEscape(workflowID), url.PathEscape(hostname))},
				},
			},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			results.ColStatus: func(value any) template.HTML {
				status, ok := value.(string)
				if !ok || status == "" {
					return template.HTML(`<span nve-text="body sm muted">—</span>`)
				}
				b := resultStatusToBadge(status)
				attr := ""
				if b.BadgeStatus != "" {
					attr = fmt.Sprintf(` status="%s"`, template.HTMLEscapeString(b.BadgeStatus))
				}
				return template.HTML(fmt.Sprintf(`<nve-badge%s size="sm">%s</nve-badge>`, attr, template.HTMLEscapeString(b.Label)))
			},
		},
		SubRowAccordion: &htmlutil.SubRowAccordion{Enabled: true, IDField: "id"},
		SubRowFormatter: formatSingleNodeSubRow,
	}, &singleNodeTestDetailsProvider{
		resultsStore:        m.resultsStore,
		classificationStore: m.classificationStore,
		workflowID:          workflowID,
		hostname:            hostname,
	})
}

func formatSingleNodeSubRow(row any) template.HTML {
	rowMap, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	subRow, ok := rowMap["_subRow"].(singleNodeData)
	if !ok {
		return ""
	}
	subRowJSON, err := json.Marshal(subRow)
	if err != nil {
		return ""
	}

	var sb strings.Builder
	// flex:1 expands this single item to fill the flex-row wrapper the table framework wraps subrow content in.
	sb.WriteString(`<div style="flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--nve-ref-size-300); padding: var(--nve-ref-size-100) 0">`)
	sb.WriteString(`<span data-panel-data="`)
	sb.WriteString(html.EscapeString(string(subRowJSON)))
	sb.WriteString(`" hidden></span>`)

	// only show Failures and Metrics if they exist
	if len(subRow.Failures) == 0 && len(subRow.Metrics) == 0 {
		sb.WriteString(`<p nve-text="body muted" style="margin: 0">No Data Found</p>`)
	} else {
		esc := func(s string) template.HTML { return template.HTML(html.EscapeString(s)) }
		if len(subRow.Failures) > 0 {
			sb.WriteString(`<h3 nve-text="heading sm semibold" style="margin: 0">Failures</h3>`)
			sb.WriteString(`<div class="single-node-detail-table-scroll" style="width: 100%; max-width: 100%; min-width: 0">`)
			grid := htmlutil.StaticGrid{
				Headers: []string{
					"Test step", "Failure category", "Failure severity", "Normalized reason",
					"Likely root cause", "Error message", "Classifier", "Shadow verdict", "PRISM reasoning",
				},
				CellClass: "single-node-detail-text-cell",
			}
			for _, f := range subRow.Failures {
				grid.Rows = append(grid.Rows, []template.HTML{
					esc(f.TestStep), esc(f.FailureCategory), esc(f.FailureSeverity),
					esc(f.FailureReason), esc(f.LikelyRootCause), esc(f.ErrorMessage),
					esc(f.ClassifierSource), esc(f.ShadowVerdict), esc(f.PrismReasoning),
				})
			}
			sb.WriteString(string(grid.Render()))
			sb.WriteString(`</div>`)
		}
		if len(subRow.Metrics) > 0 {
			sb.WriteString(`<h3 nve-text="heading sm semibold" style="margin: 0">Metrics</h3>`)
			sb.WriteString(`<div class="single-node-detail-table-scroll" style="width: 100%; max-width: 100%; min-width: 0">`)
			grid := htmlutil.StaticGrid{
				Headers: []string{
					"Metric name", "Passed", "Value", "Expected value", "Delta", "Threshold min", "Threshold max",
				},
				CellClass: "single-node-detail-text-cell",
			}
			for _, m := range subRow.Metrics {
				var passedBadge template.HTML
				switch m.Passed {
				case "True":
					passedBadge = `<nve-badge status="finished" size="sm">True</nve-badge>`
				case "False":
					passedBadge = `<nve-badge status="failed" size="sm">False</nve-badge>`
				default:
					passedBadge = `<nve-badge status="pending" size="sm">N/A</nve-badge>`
				}
				grid.Rows = append(grid.Rows, []template.HTML{
					esc(m.Name), passedBadge, esc(m.ValueWithUnit), esc(m.ExpectedValue),
					esc(m.Delta), esc(m.ThresholdMin), esc(m.ThresholdMax),
				})
			}
			sb.WriteString(string(grid.Render()))
			sb.WriteString(`</div>`)
		}
	}

	sb.WriteString(`</div>`)
	return template.HTML(sb.String())
}

// exportSingleNodeCSV writes all test results for a single node as CSV, paginating through
// all cursor pages to bypass the store's per-page size limit.
func (m *Module) exportSingleNodeCSV(w http.ResponseWriter, r *http.Request, workflowID, hostname string) {
	ctx := r.Context()

	filename := fmt.Sprintf("single-node-test-details-%s-%s",
		htmlutil.SanitizeIDSegment(workflowID),
		htmlutil.SanitizeIDSegment(hostname))

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename+".csv"))
	w.Header().Set("Cache-Control", "no-cache")

	csvWriter := csv.NewWriter(w)

	headers := []string{"#", "Test Name", "Test Status", "Duration", "Start Time", "End Time"}
	if err := csvWriter.Write(headers); err != nil {
		http.Error(w, "failed to write CSV header", http.StatusInternalServerError)
		return
	}
	defer csvWriter.Flush()

	var cursor string
	rowNum := 0
	for {
		if err := ctx.Err(); err != nil {
			m.logger.Info("CSV export: client disconnected", "err", err, "rowsWritten", rowNum)
			return
		}

		result, err := m.resultsStore.GetScreenTestReports(ctx, &results.GetScreenTestReportsOptions{
			WorkflowID: workflowID,
			Hostname:   hostname,
			TestType:   []string{results.TestTypeSNST},
			PageSize:   200,
			Cursor:     cursor,
			SortColumn: results.ColStartTime,
			SortDir:    "desc",
			Filters:    parseCSVFilters(r),
		})
		if err != nil {
			m.logger.Error("CSV export: failed to get reports", "err", err, "rowsWritten", rowNum)
			csvWriter.Write([]string{"ERROR", fmt.Sprintf("export interrupted after %d rows: %v", rowNum, err)})
			csvWriter.Flush()
			return
		}

		for _, rpt := range result.Reports {
			rowNum++
			startStr := naDisplay
			if rpt.StartTime != nil {
				startStr = rpt.StartTime.Format(time.RFC3339)
			}
			endStr := naDisplay
			if rpt.EndTime != nil {
				endStr = rpt.EndTime.Format(time.RFC3339)
			}
			row := []string{
				fmt.Sprintf("%d", rowNum),
				htmlutil.CSVText(na(rpt.TestName)),
				htmlutil.CSVText(na(rpt.Status)),
				formatDuration(rpt.StartTime, rpt.EndTime),
				startStr,
				endStr,
			}
			if err := csvWriter.Write(row); err != nil {
				return
			}
		}

		csvWriter.Flush()

		if result.NextCursor == "" {
			break
		}
		cursor = result.NextCursor
	}
}

// parseCSVFilters extracts filter params from the request for CSV export.
func parseCSVFilters(r *http.Request) map[string]string {
	filters := make(map[string]string)
	if v := r.URL.Query().Get("filter_status"); v != "" {
		filters[results.ColStatus] = v
	}
	if v := r.URL.Query().Get("filter_test_name"); v != "" {
		filters[results.ColTestName] = v
	}
	return filters
}

// renderSingleNodeTestDetailsTableHTML renders the single-node test details table to HTML for embedding in the full report page.
func (m *Module) renderSingleNodeTestDetailsTableHTML(r *http.Request, workflowID, hostname string) (template.HTML, error) {
	table, err := m.createSingleNodeTestDetailsTable(workflowID, hostname)
	if err != nil {
		return "", err
	}
	return table.RenderWithRequest(r)
}
