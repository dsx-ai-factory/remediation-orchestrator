// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

/*
 * This file contains the table providers and helpers for the report page's
 * Test Details tables (MNST per-group) and SNST Node Health Matrix table.
 *
 * MNST provider delegates sorting, filtering, and pagination to the database
 * via GetResultsBySummaryIDPaginated (same pattern as screentest_ui_test_results.go).
 *
 * SNST provider wraps the in-memory NodeTestMatrix and exposes it as an
 * htmlutil.Table with dynamic columns (one per test name).
 *
 * Routes:
 *   GET /screen-test/report/test-details/{summaryID}
 *   GET /screen-test/report/snst-matrix/{workflowID}
 */

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// reportResultsStore is the minimal interface needed by the report table provider.
type reportResultsStore interface {
	GetResultsBySummaryIDPaginated(ctx context.Context, opts results.GetResultsBySummaryIDArgs) (*results.GetResultsBySummaryIDResult, error)
}

type reportTestDetailsTableParams struct {
	SummaryID  int64
	WorkflowID string
	TestType   string
	// TestNameFilter seeds the table's own test-name filter from the report's,
	// so the table doesn't keep listing every test beside a filtered accordion.
	TestNameFilter string
}

// reportTestDetailsProvider implements htmlutil.DataProvider by querying the
// database on every request, letting PostgreSQL handle sort/filter/pagination.
type reportTestDetailsProvider struct {
	store      reportResultsStore
	summaryID  int64
	workflowID string
	testType   string
}

const reportFailureAnalysisText = "See Failure Analysis below"

type statusWithArtifact struct {
	Status       string
	ArtifactPath string
	ResultID     int64
}

func (p *reportTestDetailsProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	opts := results.GetResultsBySummaryIDArgs{
		SummaryID:    p.summaryID,
		StatusFilter: req.Filters[results.ColStatus],
		TestName:     req.Filters[results.ColTestName],
		SortColumn:   req.SortColumn,
		SortDir:      string(req.SortDir),
		Page:         req.Page,
		PageSize:     req.PageSize,
	}

	result, err := p.store.GetResultsBySummaryIDPaginated(ctx, opts)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("summary %d: failed to get test results: %w", p.summaryID, err)
	}

	rows := make([]any, len(result.Rows))
	for i, r := range result.Rows {
		var durationStr string
		if r.StartTime != nil && r.EndTime != nil {
			durationStr = htmlutil.FormatDuration(r.EndTime.Sub(*r.StartTime))
		}

		failureReason := ""
		if r.Status == results.StatusFailed || r.Status == results.StatusErrored {
			failureReason = reportFailureAnalysisText
		}

		rows[i] = map[string]any{
			results.ColTestName: r.TestName,
			results.ColStatus: statusWithArtifact{
				Status:       r.Status,
				ArtifactPath: r.ArtifactPath,
				ResultID:     r.ID,
			},
			results.ColDuration: durationStr,
			results.ColRetries:  r.RetryCount,
			results.ColNotes:    failureReason,
		}
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: result.TotalCount,
	}, nil
}

var testStatusEnumOptions = map[string]string{
	results.StatusPassed:    "Passed",
	results.StatusFailed:    "Failed",
	results.StatusSkipped:   "Skipped",
	results.StatusErrored:   "Errored",
	results.StatusCancelled: "Cancelled",
	results.StatusUnknown:   "Unknown",
}

func (m *Module) createReportTestDetailsTable(p *reportTestDetailsTableParams) (*htmlutil.Table, error) {
	provider := &reportTestDetailsProvider{
		store:      m.resultsStore,
		summaryID:  p.SummaryID,
		workflowID: p.WorkflowID,
		testType:   p.TestType,
	}
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               fmt.Sprintf("report-test-details-%d", p.SummaryID),
		Name:             "screen-test-report-test-details",
		BasePath:         fmt.Sprintf("/screen-test/report/test-details/%d", p.SummaryID),
		ExtraQueryParams: []string{"workflowID", "testType"},
		Columns: []htmlutil.Column{
			{
				ID:         results.ColTestName,
				Header:     "Test Name",
				Field:      results.ColTestName,
				Sortable:   true,
				Filterable: true,
				FilterType: "text",
				Pinned:     true,
				Href: func(row any) string {
					// SNST only has many test names per node, we have a separate page for that
					if provider.testType == results.TestTypeSNST || provider.workflowID == "" {
						return ""
					}
					rowMap, ok := row.(map[string]any)
					if !ok {
						return ""
					}
					testName, _ := rowMap[results.ColTestName].(string)
					if testName == "" {
						return ""
					}
					wf := url.PathEscape(provider.workflowID)
					return fmt.Sprintf("/screen-test/report/%s/%s/%s", wf, url.PathEscape(provider.testType), url.PathEscape(testName))
				},
			},
			{
				ID:                results.ColStatus,
				Header:            "Status",
				Field:             results.ColStatus,
				Sortable:          true,
				Filterable:        true,
				FilterType:        "select",
				EnumOptions:       testStatusEnumOptions,
				MultiSelectFilter: true,
				Width:             "140px",
			},
			{
				ID:       results.ColDuration,
				Header:   "Duration",
				Field:    results.ColDuration,
				Sortable: true,
				Width:    "150px",
			},
			{
				ID:       results.ColRetries,
				Header:   "Retries",
				Field:    results.ColRetries,
				Sortable: true,
				Width:    "120px",
			},
			{
				ID:          results.ColNotes,
				Header:      "Notes",
				Field:       results.ColNotes,
				WrapContent: true,
			},
		},
		DefaultSort: &htmlutil.SortOption{
			Column:    results.ColTestName,
			Direction: htmlutil.SortAsc,
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			results.ColStatus: func(value any) template.HTML {
				var status, artifactPath string
				var resultID int64
				switch v := value.(type) {
				case statusWithArtifact:
					status = v.Status
					artifactPath = v.ArtifactPath
					resultID = v.ResultID
				case string:
					status = v
				default:
					return template.HTML("—")
				}

				var badge string
				switch status {
				case results.StatusPassed:
					badge = `<nve-badge status="finished">Pass</nve-badge>`
				case results.StatusFailed:
					badge = `<nve-badge status="failed">Fail</nve-badge>`
				case results.StatusSkipped:
					badge = `<nve-badge status="ignored">Skip</nve-badge>`
				case results.StatusErrored:
					badge = `<nve-badge status="failed">Error</nve-badge>`
				case results.StatusCancelled:
					badge = `<nve-badge status="stopping">Cancel</nve-badge>`
				default:
					badge = fmt.Sprintf(`<nve-badge status="unknown">%s</nve-badge>`, template.HTMLEscapeString(status))
				}

				if artifactPath != "" {
					// The download endpoint streams with an attachment disposition, so
					// a same-origin anchor saves in place. The tenant is added to the
					// href by the global injectTenantParam handler on click.
					badge += fmt.Sprintf(
						` <a href="/screen-test/results/%d/artifacts" aria-label="Download artifact" style="text-decoration: none"><nve-icon-button icon-name="download" container="flat" size="sm" style="--nve-icon-button-color: var(--nve-sys-status-warning-color)"></nve-icon-button></a>`,
						resultID,
					)
				}

				return template.HTML(badge)
			},
			results.ColDuration: func(value any) template.HTML {
				if s, ok := value.(string); ok && s != "" {
					return template.HTML(template.HTMLEscapeString(s))
				}
				return template.HTML(`<span nve-text="body sm muted">—</span>`)
			},
			results.ColRetries: func(value any) template.HTML {
				count, ok := value.(int)
				if !ok || count == 0 {
					return template.HTML(`<span nve-text="body sm muted">—</span>`)
				}
				return template.HTML(fmt.Sprintf(`<nve-badge status="warning">%dx</nve-badge>`, count))
			},
			results.ColNotes: func(value any) template.HTML {
				if s, ok := value.(string); ok && s != "" {
					return template.HTML(fmt.Sprintf(
						`<span nve-text="body sm" style="color: var(--nve-sys-status-failed-color)">%s</span>`,
						template.HTMLEscapeString(s),
					))
				}
				return template.HTML(`<span nve-text="body sm muted">—</span>`)
			},
		},
	}, provider)
}

// renderTestDetailsTableHTML pre-renders a test details table to HTML for embedding in the report template.
// A synthetic request is constructed because htmlutil.Table only exposes RenderWithRequest;
func (m *Module) renderTestDetailsTableHTML(ctx context.Context, params *reportTestDetailsTableParams) (template.HTML, error) {
	table, err := m.createReportTestDetailsTable(params)
	if err != nil {
		return "", fmt.Errorf("failed to create test details table: %w", err)
	}

	q := url.Values{}
	if params.WorkflowID != "" {
		q.Set("workflowID", params.WorkflowID)
	}
	if params.TestType != "" {
		q.Set("testType", params.TestType)
	}
	if params.TestNameFilter != "" {
		// The table reads its column filters from filter_<colID>, and round-trips
		// them into its own HTMX URLs, so seeding it here survives interaction.
		q.Set("filter_"+results.ColTestName, params.TestNameFilter)
	}
	reqURL := fmt.Sprintf("/screen-test/report/test-details/%d", params.SummaryID)
	if enc := q.Encode(); enc != "" {
		reqURL += "?" + enc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}
	return table.RenderWithRequest(req)
}

// handleReportTestDetailsTable serves HTMX partial updates for the test details table.
func (m *Module) handleReportTestDetailsTable(w http.ResponseWriter, r *http.Request) {
	// htmlutil.Table.ServeHTTP checks r.Header.Get("HX-Push-Url"); when the
	// value is not "false" it copies the table's internal URL into the
	// response header w.Header().Set("HX-Push-Url", ...), which tells HTMX
	// to update the browser address bar. Setting it to "false" on the request
	// short-circuits that logic, preventing per-table URLs from replacing the
	// report page URL in a multi-table view.
	r.Header.Set("HX-Push-Url", "false")

	summaryIDStr := r.PathValue("summaryID")
	summaryID, err := strconv.ParseInt(summaryIDStr, 10, 64)
	if err != nil || summaryID <= 0 {
		http.Error(w, "Invalid summary ID", http.StatusBadRequest)
		return
	}

	table, err := m.createReportTestDetailsTable(&reportTestDetailsTableParams{
		SummaryID:  summaryID,
		WorkflowID: r.URL.Query().Get("workflowID"),
		TestType:   r.URL.Query().Get("testType"),
	})
	if err != nil {
		m.logger.Error("Failed to create test details table", "error", err, "summary_id", summaryID)
		http.Error(w, "Failed to load test details", http.StatusInternalServerError)
		return
	}

	table.ServeHTTP(w, r)
}

// ---------------------------------------------------------------------------
// SNST Node Health Matrix table (dynamic columns)
// ---------------------------------------------------------------------------

const (
	snstColHostname   = "hostname"
	snstColNodeStatus = "node_status"
)

type snstCellValue struct {
	Runs           []CellData
	Classification failureCategoryDisplay
	Hostname       string // node id; lets the cell chip carry the subrow-toggle data-row-id
}

// snstMatrixProvider implements htmlutil.DataProvider over an in-memory
// NodeTestMatrix. Each row is a node; each test name becomes a column whose
// value is the cell status string (PASSED / FAILED / SKIPPED / …).
type snstMatrixProvider struct {
	matrix          *NodeTestMatrix
	classifications map[string]map[string]failureCategoryDisplay // hostname → testName → classification
}

func (p *snstMatrixProvider) GetData(_ context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	nodes := make([]string, len(p.matrix.Nodes))
	copy(nodes, p.matrix.Nodes)

	// Filter by hostname substring
	if hostFilter := req.Filters[snstColHostname]; hostFilter != "" {
		lower := strings.ToLower(hostFilter)
		filtered := make([]string, 0, len(nodes))
		for _, n := range nodes {
			if strings.Contains(strings.ToLower(n), lower) {
				filtered = append(filtered, n)
			}
		}
		nodes = filtered
	}

	// Filter by per-node overall status (passed / failed)
	if statusFilter := req.Filters[snstColNodeStatus]; statusFilter != "" {
		if statusFilter != "passed" && statusFilter != "failed" {
			return htmlutil.TableData{}, fmt.Errorf("%w: %q", results.ErrInvalidStatusFilter, statusFilter)
		}
		wantPassed := statusFilter == "passed"
		filtered := make([]string, 0, len(nodes))
		for _, n := range nodes {
			if p.matrix.NodePassed[n] == wantPassed {
				filtered = append(filtered, n)
			}
		}
		nodes = filtered
	}

	// Filter by individual test column statuses
	for _, testName := range p.matrix.Tests {
		if filterVal := req.Filters[testName]; filterVal != "" {
			allowedStatuses := strings.Split(filterVal, ",")
			if err := results.ValidateStatuses(allowedStatuses); err != nil {
				return htmlutil.TableData{}, err
			}
			statusMap := make(map[string]bool)
			for _, s := range allowedStatuses {
				statusMap[s] = true
			}

			filtered := make([]string, 0, len(nodes))
			for _, n := range nodes {
				if statusMap[p.cellStatus(n, testName)] {
					filtered = append(filtered, n)
				}
			}
			nodes = filtered
		}
	}

	// Sort
	sortCol := req.SortColumn
	sortDir := req.SortDir
	if sortCol == "" {
		sortCol = snstColHostname
		sortDir = htmlutil.SortAsc
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		var vi, vj string
		if sortCol == snstColHostname {
			vi, vj = nodes[i], nodes[j]
		} else {
			vi = p.cellStatus(nodes[i], sortCol)
			vj = p.cellStatus(nodes[j], sortCol)
		}
		if sortDir == htmlutil.SortDesc {
			return vi > vj
		}
		return vi < vj
	})

	total := len(nodes)

	// Paginate
	page, pageSize := req.Page, req.PageSize
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 25
	}
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	pageNodes := nodes[start:end]

	rows := make([]any, len(pageNodes))
	for i, hostname := range pageNodes {
		row := map[string]any{
			snstColHostname:   hostname,
			snstColNodeStatus: p.matrix.NodePassed[hostname],
		}
		for _, testName := range p.matrix.Tests {
			row[testName] = snstCellValue{
				Runs:           p.cellRuns(hostname, testName),
				Classification: p.classifications[hostname][testName],
				Hostname:       hostname,
			}
		}
		rows[i] = row
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: total,
	}, nil
}

func (p *snstMatrixProvider) cellStatus(hostname, testName string) string {
	if nodeRow, ok := p.matrix.Cells[hostname]; ok {
		if cell, ok := nodeRow[testName]; ok {
			if cell.HostStatus != "" {
				return cell.HostStatus
			}
			return cell.Status
		}
	}
	return ""
}

// cellRuns returns every run for a (node, test), in execution order, for display.
func (p *snstMatrixProvider) cellRuns(hostname, testName string) []CellData {
	if nodeRow, ok := p.matrix.Runs[hostname]; ok {
		return nodeRow[testName]
	}
	return nil
}

// createSNSTMatrixTable builds an htmlutil.Table with dynamic columns derived
// from the test names in the matrix.
func (m *Module) createSNSTMatrixTable(workflowID string, matrix *NodeTestMatrix, classifications map[string]map[string]failureCategoryDisplay, subrowAnalysis map[string][]failureAnalysisView) (*htmlutil.Table, error) {
	columns := []htmlutil.Column{
		{
			ID:         snstColHostname,
			Header:     "Node",
			Field:      snstColHostname,
			Sortable:   true,
			Filterable: true,
			FilterType: "text",
			Pinned:     true,
			Class:      "snst-matrix-node-col",
			Href: func(row any) string {
				r, _ := row.(map[string]any)
				hostname, _ := r[snstColHostname].(string)
				return fmt.Sprintf("/screen-test/report/%s/%s", workflowID, url.PathEscape(hostname))
			},
			HrefTarget: "_blank",
		},
	}

	// When there are many test columns, fix their width so the grid scrolls
	// horizontally instead of squishing everything. When there are few columns,
	// omit the width so they fill the available space naturally.
	var testColClass string
	if len(matrix.Tests) > 6 {
		testColClass = "snst-matrix-test-col"
	}

	effectiveStatus := func(c CellData) string {
		if c.HostStatus != "" {
			return c.HostStatus
		}
		return c.Status
	}

	cellCopyValue := func(v any) string {
		var runs []CellData
		switch cv := v.(type) {
		case snstCellValue:
			runs = cv.Runs
		default:
			return fmt.Sprintf("%v", v)
		}
		statuses := make([]string, 0, len(runs))
		for _, c := range runs {
			statuses = append(statuses, effectiveStatus(c))
		}
		return strings.Join(statuses, ", ")
	}

	for _, testName := range matrix.Tests {
		// Group size (e.g. "nvssvt ×9") lives in the header; cells just show status.
		header := testName
		if size := matrix.GroupSize(testName); size > 1 {
			header = fmt.Sprintf("%s ×%d", testName, size)
		}
		columns = append(columns, htmlutil.Column{
			ID:                testName,
			Header:            header,
			Field:             testName,
			Sortable:          false,
			Filterable:        true,
			FilterType:        "select",
			EnumOptions:       testStatusEnumOptions,
			MultiSelectFilter: true,
			Class:             testColClass,
			CopyValue:         cellCopyValue,
		})
	}

	emptyCell := template.HTML(`<span nve-text="body sm muted">—</span>`)

	badgeAttrLabel := func(status string) (attr, label string) {
		switch status {
		case results.StatusPassed:
			return ` status="finished"`, "Pass"
		case results.StatusFailed:
			return ` status="failed"`, "Fail"
		case results.StatusErrored:
			return ` status="failed"`, "Error"
		case results.StatusSkipped:
			return ` status="pending"`, "Skip"
		default:
			return "", status
		}
	}
	statusBadge := func(status, text string) string {
		attr, _ := badgeAttrLabel(status)
		return fmt.Sprintf(`<nve-badge%s size="sm">%s</nve-badge>`, attr, template.HTMLEscapeString(text))
	}
	badgeLabel := func(status string) string {
		_, label := badgeAttrLabel(status)
		return label
	}
	// The download endpoint streams with an attachment disposition, so a plain
	// same-origin link triggers a save in place — no target="_blank" (which
	// would leave a blank tab behind).
	downloadButton := func(resultID int64) string {
		return fmt.Sprintf(
			` <a href="/screen-test/results/%d/artifacts" aria-label="Download artifact" style="text-decoration: none"><nve-icon-button icon-name="download" container="flat" size="sm" style="--nve-icon-button-color: var(--nve-sys-status-warning-color)"></nve-icon-button></a>`,
			resultID,
		)
	}
	// viewLinkBadge renders the status badge as a link to the artifact's inline
	// view. No target="_blank": the endpoint shares the Remediation Orchestrator origin, so opening a
	// new tab is the caller's choice (middle-click), not ours. The tenant is
	// added to the href by the global injectTenantParam handler on click.
	viewLinkBadge := func(resultID int64, status string) string {
		attr, label := badgeAttrLabel(status)
		return fmt.Sprintf(
			`<a href="/screen-test/results/%d/artifacts/view" aria-label="View artifact" title="View artifact" style="text-decoration: none"><nve-badge%s size="sm" style="cursor: pointer">%s</nve-badge></a>`,
			resultID, attr, template.HTMLEscapeString(label),
		)
	}

	// worstStatus returns the most severe status across runs; it drives the
	// collapsed summary badge so a single failure is never hidden behind passes.
	worstStatus := func(runs []CellData) string {
		rank := func(s string) int {
			switch s {
			case results.StatusFailed, results.StatusErrored:
				return 3
			case results.StatusSkipped:
				return 1
			case results.StatusPassed:
				return 0
			default:
				return 2
			}
		}
		worst, worstRank := "", -1
		for _, c := range runs {
			if s := effectiveStatus(c); rank(s) > worstRank {
				worst, worstRank = s, rank(s)
			}
		}
		return worst
	}

	// makeStatusBadgeFormatter builds a per-column cell formatter. A single run is a
	// plain badge; a test that ran more than once (duplicate healthcheck, nvssvt
	// subtests) collapses into a count badge that opens a toggletip listing each run
	// with its own download. Rows are labeled with the column's test name since the
	// runs share it in production.
	makeStatusBadgeFormatter := func(testName string) htmlutil.FieldFormatter {
		return func(value any) template.HTML {
			var runs []CellData
			var classification failureCategoryDisplay
			var hostname string
			switch cv := value.(type) {
			case snstCellValue:
				runs = cv.Runs
				classification = cv.Classification
				hostname = cv.Hostname
			}
			if len(runs) == 0 {
				return emptyCell
			}
			var failureIDs []string
			for _, analysis := range subrowAnalysis[hostname] {
				if analysis.TestName == testName {
					failureIDs = append(failureIDs, strconv.FormatInt(analysis.FailureID, 10))
				}
			}
			slotOptions := failureCategorySlotOptions{
				Surface: "snst-matrix", RowID: hostname, MatrixFailureIDs: strings.Join(failureIDs, " "),
			}
			if len(runs) == 1 {
				c := runs[0]
				s := effectiveStatus(c)
				if s == "" {
					return emptyCell
				}
				out := statusBadge(s, badgeLabel(s))
				if c.ArtifactPath != "" {
					out = viewLinkBadge(c.ResultID, s) + downloadButton(c.ResultID)
				}
				if classification.FailureID > 0 && (s == results.StatusFailed || s == results.StatusErrored) {
					out += string(failureCategorySlot(classification, slotOptions))
				}
				return template.HTML(`<span nve-layout="row gap:xs align:vertical-center">` + out + `</span>`)
			}

			worst := worstStatus(runs)
			// Unique per cell: a result ID is unique per (node, test) run row.
			tipID := fmt.Sprintf("snst-runs-%d", runs[0].ResultID)
			var b strings.Builder
			fmt.Fprintf(&b, `<nve-toggletip id="%s" position="bottom" closable arrow style="--width: 280px; --padding: var(--nve-ref-space-md)"><div nve-layout="column gap:sm">`, tipID)
			// Title row keeps the top-right clear for the toggletip's close button so it
			// never collides with a run's download button.
			fmt.Fprintf(&b, `<span nve-text="body sm medium" style="padding-right: var(--nve-ref-space-xl)">%d test runs</span>`, len(runs))
			b.WriteString(`<div nve-layout="column gap:sm">`)
			for _, c := range runs {
				s := effectiveStatus(c)
				b.WriteString(`<span nve-layout="row gap:lg" style="align-items: center; justify-content: space-between">`)
				b.WriteString(`<span nve-layout="row gap:xs" style="align-items: center">`)
				if c.ArtifactPath != "" {
					b.WriteString(viewLinkBadge(c.ResultID, s))
				} else {
					b.WriteString(statusBadge(s, badgeLabel(s)))
				}
				fmt.Fprintf(&b, `<span nve-text="body sm">%s</span>`, template.HTMLEscapeString(testName))
				b.WriteString(`</span>`)
				if c.ArtifactPath != "" {
					b.WriteString(downloadButton(c.ResultID))
				}
				b.WriteString(`</span>`)
			}
			b.WriteString(`</div></div></nve-toggletip>`)
			// Trigger: status badge plus a caret so the cell reads as expandable.
			// The run count lives in the column header, not here.
			fmt.Fprintf(&b, `<nve-button popovertarget="%s" container="flat" size="sm"><span nve-layout="row gap:xs" style="align-items: center">`, tipID)
			b.WriteString(statusBadge(worst, badgeLabel(worst)))
			b.WriteString(`<nve-icon name="caret" direction="down" size="sm"></nve-icon></span></nve-button>`)
			// One chip per cell matches the single worst-status-per-cell design; one per run would duplicate intent already expressed by the collapsed badge.
			if classification.FailureID > 0 && (worst == results.StatusFailed || worst == results.StatusErrored) {
				b.WriteString(string(failureCategorySlot(classification, slotOptions)))
			}
			return template.HTML(`<span nve-layout="row gap:xs align:vertical-center">` + b.String() + `</span>`)
		}
	}

	formatters := map[string]htmlutil.FieldFormatter{
		snstColHostname: func(value any) template.HTML {
			s, _ := value.(string)
			return template.HTML(fmt.Sprintf(
				`<span nve-text="body sm medium" style="font-family: monospace">%s</span>`,
				template.HTMLEscapeString(s),
			))
		},
	}
	for _, testName := range matrix.Tests {
		formatters[testName] = makeStatusBadgeFormatter(testName)
	}

	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               fmt.Sprintf("snst-matrix-%s", htmlutil.SanitizeIDSegment(workflowID)),
		Name:             "screen-test-snst-matrix",
		Title:            "Node Health Matrix",
		Subtitle:         fmt.Sprintf("%d nodes · %d test runs", len(matrix.Nodes), matrix.TotalRuns()),
		BasePath:         fmt.Sprintf("/screen-test/report/snst-matrix/%s", workflowID),
		Columns:          columns,
		DefaultSort:      &htmlutil.SortOption{Column: snstColHostname, Direction: htmlutil.SortAsc},
		FieldFormatters:  formatters,
		ExtraQueryParams: []string{"tenant"},
		// table.html gates the caret on non-empty subrow content, so returning ""
		// for an all-pass node leaves it with no dead toggle.
		SubRowAccordion: &htmlutil.SubRowAccordion{Enabled: true, IDField: snstColHostname},
		SubRowFormatter: func(row any) template.HTML {
			rowMap, ok := row.(map[string]any)
			if !ok {
				return ""
			}
			hostname, _ := rowMap[snstColHostname].(string)
			return renderSNSTSubRow(subrowAnalysis[hostname], m.config.CorrectionCaptureEnabled)
		},
	}, &snstMatrixProvider{matrix: matrix, classifications: classifications})
}

func (m *Module) renderSNSTMatrixTableHTML(ctx context.Context, workflowID string, matrix *NodeTestMatrix, classifications map[string]map[string]failureCategoryDisplay) (template.HTML, error) {
	table, err := m.createSNSTMatrixTable(workflowID, matrix, classifications, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create SNST matrix table: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("/screen-test/report/snst-matrix/%s", workflowID), nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}
	return table.RenderWithRequest(req)
}

// handleReportSNSTMatrixTable serves HTMX partial updates for the SNST matrix table.
// On each request the matrix is rebuilt from the database so that sort/filter/pagination
// work without server-side session state.
func (m *Module) handleReportSNSTMatrixTable(w http.ResponseWriter, r *http.Request) {
	r.Header.Set("HX-Push-Url", "false")

	workflowID := r.PathValue("workflowID")
	if workflowID == "" {
		http.Error(w, "Missing workflow ID", http.StatusBadRequest)
		return
	}

	matrix, snstSummaryIDs, err := m.buildSNSTMatrixForWorkflow(r.Context(), workflowID)
	if err != nil {
		m.logger.Error("Failed to build SNST matrix", "error", err, "workflow_id", workflowID)
		http.Error(w, "Failed to load SNST matrix", http.StatusInternalServerError)
		return
	}

	var classMap map[string]map[string]failureCategoryDisplay
	var subrowAnalysis map[string][]failureAnalysisView
	if m.classificationStore != nil && len(snstSummaryIDs) > 0 {
		clss, cerr := m.classificationStore.GetClassificationsForSummaries(r.Context(), snstSummaryIDs)
		if cerr != nil {
			m.logger.Error("Failed to load PRISM classifications", "error", cerr, "workflow_id", workflowID)
			http.Error(w, "Failed to load PRISM classifications", http.StatusInternalServerError)
			return
		}
		var noHostname int
		classMap, noHostname = buildNodeClassificationMap(clss)
		if noHostname > 0 {
			m.logger.Warn("classified failures with no node hostname — chips not rendered", "count", noHostname, "workflow_id", workflowID)
		}
		// Same rows feed the analysis subrow; no-hostname failures already warned above.
		subrowAnalysis, _ = buildNodeSubrowAnalysis(clss, m.classifierFlagsFromConfig(), m.config.CorrectionCaptureEnabled)
	}

	table, err := m.createSNSTMatrixTable(workflowID, matrix, classMap, subrowAnalysis)
	if err != nil {
		m.logger.Error("Failed to create SNST matrix table", "error", err, "workflow_id", workflowID)
		http.Error(w, "Failed to load SNST matrix", http.StatusInternalServerError)
		return
	}

	table.ServeHTTP(w, r)
}

func (m *Module) buildSNSTMatrixForWorkflow(ctx context.Context, workflowID string) (*NodeTestMatrix, []int64, error) {
	summaries, _, err := m.getSummaries(ctx, workflowID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get summaries: %w", err)
	}

	var snstSummaryIDs []int64
	for _, s := range summaries {
		if s.TestType == "SNST" {
			snstSummaryIDs = append(snstSummaryIDs, s.ID)
		}
	}
	if len(snstSummaryIDs) == 0 {
		return &NodeTestMatrix{}, nil, nil
	}

	testNodeData, err := m.resultsStore.GetTestResultsWithNodes(ctx, snstSummaryIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get test results with nodes: %w", err)
	}

	return buildNodeTestMatrix(testNodeData), snstSummaryIDs, nil
}

// categoryChip renders a PRISM category as a severity-neutral accent badge.
// A non-empty rowID also makes the chip a subrow toggle, reusing the role the
// shared table handler already dispatches on so this needs no JS of its own.
// The subrow is per node, not per chip, so every chip on a row opens the same
// panel and toggling from any of them is the same gesture. Mouse only — the
// caret stays the keyboard control.
func categoryChip(category, rowID string) string {
	return categoryChipWithProvenance(category, rowID, false)
}

func categoryDisplayLabel(category string) string {
	switch category {
	case ClassificationCategoryInfrastructure:
		return "INFRA"
	case ClassificationCategorySoftware:
		return "SW"
	default:
		return category
	}
}

// categoryChipWithProvenance marks a category an operator chose. Operator
// categories take precedence over the classifier's everywhere they exist, so
// without a marker a corrected chip is indistinguishable from a PRISM verdict
// and a recorded correction becomes invisible on the surface that shows it.
//
// The marker is a prefix icon rather than a different status: status carries
// severity here, and overloading it would make a corrected GPU failure read as
// a different kind of failure rather than a differently-sourced label.
func categoryChipWithProvenance(category, rowID string, corrected bool) string {
	toggle := ""
	if rowID != "" {
		toggle = fmt.Sprintf(` data-role="subrow-toggle" data-row-id="%s" style="cursor: pointer" title="Show failure analysis"`, template.HTMLEscapeString(rowID))
	}
	mark := ""
	if corrected {
		mark = `<nve-icon slot="prefix-icon" name="person" size="sm"></nve-icon>`
		if toggle == "" {
			toggle = ` title="Operator correction"`
		}
	}
	return fmt.Sprintf(` <nve-badge status="accent" size="sm" container="flat"%s>%s%s</nve-badge>`,
		toggle, mark, template.HTMLEscapeString(categoryDisplayLabel(category)))
}

func buildNodeClassificationMap(classifications []*FailureSummaryClassification) (map[string]map[string]failureCategoryDisplay, int) {
	if len(classifications) == 0 {
		return nil, 0
	}
	m := make(map[string]map[string]failureCategoryDisplay)
	var noHostname int
	// Preserve query order so larger failure IDs cannot override later summaries.
	for _, c := range classifications {
		category := ""
		corrected := c.OperatorCategory != nil && *c.OperatorCategory != ""
		if corrected {
			category = *c.OperatorCategory
		} else if c.Category != nil {
			category = *c.Category
		}
		if c.Hostname == "" {
			if category != "" {
				noHostname++
			}
			continue
		}
		if m[c.Hostname] == nil {
			m[c.Hostname] = make(map[string]failureCategoryDisplay)
		}
		// A pending failure must not hide an available category.
		if m[c.Hostname][c.TestName].Category != "" && category == "" {
			continue
		}
		m[c.Hostname][c.TestName] = failureCategoryDisplay{
			FailureID: c.FailureID,
			Category:  category,
			Corrected: corrected,
		}
	}
	return m, noHostname
}
