// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file contains the table provider for metrics table of MNST/MRST test runs.

package screentest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

type metricsDetailsProvider struct {
	resultsStore ResultsStoreProvider
	// fetched is populated in metricsTableFromRequest (one GetScreenTestReports per HTTP request)
	// to determine the mode, then reused in GetData for the same HTTP request to reuse the same report data
	fetched      *results.GetScreenTestReportsResult
	workflowID   string
	testType     string
	testName     string
	mode         metricsMode // perHost: one row per host + metric sub-rows; perTest: flat metric rows, no sub-rows
	totalMetrics int         // total number of metrics in the report
	// perHostRowsBuilt caches buildPerHostMetricRowsFromMetrics for this HTTP request so GetData
	// and renderMetricsPage (throughput matrix host order) share one aggregation pass.
	perHostRowsBuilt []any

	lastTableRequest htmlutil.TableRequest
}

// the filter enum value for metrics where Passed is nil
const metricPassedFilterNA = "na"

// metricsStoreFiltersFromTableReq returns filters safe to pass to GetScreenTestReports.
// Per-host "status" is derived from metrics in the UI, not r.status in SQL; passing it to the
// store filters out the wrong rows or returns no report.
// Per-test "metric_passed" is applied in memory (nil *bool) and must not affect the store query.
func metricsStoreFiltersFromTableReq(req htmlutil.TableRequest) map[string]string {
	if len(req.Filters) == 0 {
		return nil
	}
	out := make(map[string]string, len(req.Filters))
	for k, v := range req.Filters {
		if k == results.ColStatus || k == results.ColStatus+"_text" {
			continue
		}
		if k == results.ColMetricPassed || k == results.ColMetricPassed+"_text" {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func filterPerHostMetricRowsByStatus(rows []any, filterCSV string) []any {
	allow := filterRowsByAllowSet(filterCSV)
	if allow == nil {
		return rows
	}
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			continue
		}
		st, _ := m[results.ColStatus].(string)
		if _, ok := allow[st]; ok {
			out = append(out, row)
		}
	}
	return out
}

// filterPerTestMetricRowsByPassed keeps rows whose ColMetricPassed *bool matches the selected enum
// values ("true", "false", metricPassedFilterNA for nil). filterCSV may be comma-separated (multi-select).
func filterPerTestMetricRowsByPassed(rows []any, filterCSV string) []any {
	allow := filterRowsByAllowSet(filterCSV)
	if allow == nil {
		return rows
	}
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			continue
		}
		p, _ := m[results.ColMetricPassed].(*bool)
		var key string
		switch {
		case p == nil:
			key = metricPassedFilterNA
		case *p:
			key = "true"
		default:
			key = "false"
		}
		if _, ok := allow[key]; ok {
			out = append(out, row)
		}
	}
	return out
}

func filterRowsByAllowSet(filterCSV string) map[string]struct{} {
	if filterCSV == "" {
		return nil
	}
	var wanted []string
	for _, p := range strings.Split(filterCSV, ",") {
		if t := strings.TrimSpace(p); t != "" {
			wanted = append(wanted, t)
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	allow := make(map[string]struct{}, len(wanted))
	for _, s := range wanted {
		allow[s] = struct{}{}
	}
	return allow
}

// metricHostnameMeansPerHost reports false for nil/empty/"*" (test-level / MNST aggregate sentinel).
func metricHostnameMeansPerHost(hostname *string) bool {
	if hostname == nil {
		return false
	}
	h := strings.TrimSpace(*hostname)
	return h != "" && h != "*"
}

// metricsTableTotalRowHint is used for page-size options: per-test rows match len(metrics); per-host rows are one per distinct hostname.
func metricsTableTotalRowHint(mode metricsMode, metrics []*results.ScreentestMetric) int {
	if len(metrics) == 0 {
		return 0
	}
	if mode == perHost {
		hosts := make(map[string]struct{}, len(metrics))
		for _, m := range metrics {
			if m != nil && metricHostnameMeansPerHost(m.Hostname) {
				hosts[strings.TrimSpace(*m.Hostname)] = struct{}{}
			}
		}
		return len(hosts)
	}
	return len(metrics)
}

func newMetricsReportsOptions(workflowID, testType, testName string, baseFilters map[string]string) *results.GetScreenTestReportsOptions {
	filters := make(map[string]string)

	// copy so that we don't mutate the original map
	if baseFilters != nil {
		maps.Copy(filters, baseFilters)
	}
	// Filter by test name so GetScreenTestReports returns the one report we need for this test name.
	filters[results.ColTestName] = testName
	return &results.GetScreenTestReportsOptions{
		WorkflowID: workflowID,
		TestType:   []string{testType},
		Filters:    filters,
		PageSize:   1, // only need report for 1 test with the test name
	}
}

// paginateRows returns a slice of rows for the given 1-based page and page size
func paginateRows(all []any, page, pageSize int) (paged []any, total int) {
	total = len(all)
	if total == 0 {
		return nil, 0
	}
	if page < 1 {
		page = 1
	}
	// max is determined in createMetricsTable's possiblePageSizes
	if pageSize < 1 {
		pageSize = 1
	}
	start := (page - 1) * pageSize
	if start >= total {
		return []any{}, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return all[start:end], total
}

func buildPerHostSubRowsAndStatus(metrics []*results.ScreentestMetric) (subRowByHost map[string][]map[string]any, statusByHost map[string]string) {
	subRowByHost = make(map[string][]map[string]any)
	statusByHost = make(map[string]string)
	seenLineByHost := make(map[string]map[string]struct{})
	for _, m := range metrics {
		if !metricHostnameMeansPerHost(m.Hostname) {
			continue
		}
		h := strings.TrimSpace(*m.Hostname)
		lineKey := m.MetricName + "\x00" + m.ValueText
		if inner := seenLineByHost[h]; inner != nil {
			if _, dup := inner[lineKey]; dup {
				if currentStatus, ok := statusByHost[h]; ok {
					statusByHost[h] = updatePerHostStatus(m.Passed, currentStatus)
				} else {
					statusByHost[h] = updatePerHostStatus(m.Passed, "")
				}
				continue
			}
			inner[lineKey] = struct{}{}
		} else {
			seenLineByHost[h] = map[string]struct{}{lineKey: {}}
		}
		subRowByHost[h] = append(subRowByHost[h], map[string]any{
			results.ColMetricName:          m.MetricName,
			results.ColMetricValue:         m.ValueText,
			results.ColMetricUnit:          m.Unit,
			results.ColMetricPassed:        m.Passed,
			results.ColMetricExpectedValue: m.ExpectedValue,
			results.ColMetricThresholdMin:  m.ThresholdMin,
			results.ColMetricThresholdMax:  m.ThresholdMax,
			results.ColMetricValueDelta:    m.ValueDelta,
		})

		if currentStatus, ok := statusByHost[h]; ok {
			statusByHost[h] = updatePerHostStatus(m.Passed, currentStatus)
		} else {
			statusByHost[h] = updatePerHostStatus(m.Passed, "")
		}
	}
	return subRowByHost, statusByHost
}

func perHostMetricsTableRows(tableID string, subRowByHost map[string][]map[string]any, statusByHost map[string]string) []any {
	hosts := make([]string, 0, len(subRowByHost))
	for h := range subRowByHost {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	rows := make([]any, 0, len(hosts))
	for _, h := range hosts {
		rm := map[string]any{
			results.ColHostname: h,
			results.ColStatus:   statusByHost[h],
			"_subRow":           subRowByHost[h],
		}
		rm[metricsColPermalink] = metricsPermalinkFullID(tableID, perHost, rm)
		rows = append(rows, rm)
	}
	return rows
}

// buildPerHostMetricRowsFromMetrics aggregates metrics into one row per hostname (same order as sorted host keys)
func buildPerHostMetricRowsFromMetrics(metrics []*results.ScreentestMetric, tableID string) []any {
	subRowByHost, statusByHost := buildPerHostSubRowsAndStatus(metrics)
	return perHostMetricsTableRows(tableID, subRowByHost, statusByHost)
}

func perTestMetricsTableRows(tableID string, metrics []*results.ScreentestMetric) []any {
	rows := make([]any, len(metrics))
	for i, m := range metrics {
		hostname := ""
		if metricHostnameMeansPerHost(m.Hostname) {
			hostname = strings.TrimSpace(*m.Hostname)
		}
		rm := map[string]any{
			results.ColHostname:            hostname,
			results.ColMetricName:          m.MetricName,
			results.ColMetricValue:         m.ValueText, // numeric values are also stored as text
			results.ColMetricUnit:          m.Unit,
			results.ColMetricPassed:        m.Passed,
			results.ColMetricExpectedValue: m.ExpectedValue,
			results.ColMetricThresholdMin:  m.ThresholdMin,
			results.ColMetricThresholdMax:  m.ThresholdMax,
			results.ColMetricValueDelta:    m.ValueDelta,
		}
		rm[metricsColPermalink] = metricsPermalinkFullID(tableID, perTest, rm)
		rows[i] = rm
	}
	return rows
}

func hostnamesFromPerHostRows(rows []any) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			continue
		}
		h, _ := m[results.ColHostname].(string)
		if h != "" {
			out = append(out, h)
		}
	}
	return out
}

// defaultMetricsPageSize matches the first entry in createMetricsTable PageSizes.
const defaultMetricsPageSize = 25

func tablePage1BasedForHostname(orderedHostnames []string, hostname string, pageSize int) (page int, size int) {
	if pageSize < 1 {
		pageSize = defaultMetricsPageSize
	}
	for i, h := range orderedHostnames {
		if h == hostname {
			return i/pageSize + 1, pageSize
		}
	}
	return 1, pageSize
}

func (p *metricsDetailsProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	p.lastTableRequest = req
	statusFilter := req.Filters[results.ColStatus]
	passedFilter := req.Filters[results.ColMetricPassed]
	if p.fetched == nil {
		opts := newMetricsReportsOptions(p.workflowID, p.testType, p.testName, metricsStoreFiltersFromTableReq(req))
		var err error
		p.fetched, err = p.resultsStore.GetScreenTestReports(ctx, opts)
		if err != nil {
			return htmlutil.TableData{}, fmt.Errorf("failed to get screen test reports: %w", err)
		}
	}
	result := p.fetched
	if result == nil || len(result.Reports) == 0 {
		return htmlutil.TableData{}, fmt.Errorf("no reports found for test %s", p.testName)
	}

	metrics := result.Reports[0].Metrics
	if len(metrics) == 0 {
		// Many MNST/MRST tests (e.g. multiperf) are stored without per-metric rows; still render the page.
		return htmlutil.TableData{Rows: []any{}, TotalItems: 0}, nil
	}

	tableID := SafeMetricsTableID(p.workflowID, p.testType, p.testName)
	if p.mode == perHost {
		rows := p.perHostRowsBuilt
		if rows == nil {
			rows = buildPerHostMetricRowsFromMetrics(metrics, tableID)
			p.perHostRowsBuilt = rows
		}
		rows = filterPerHostMetricRowsByStatus(rows, statusFilter)
		paged, total := paginateRows(rows, req.Page, req.PageSize)
		return htmlutil.TableData{
			Rows:       paged,
			TotalItems: total,
		}, nil
	}

	rows := perTestMetricsTableRows(tableID, metrics)
	rows = filterPerTestMetricRowsByPassed(rows, passedFilter)
	paged, total := paginateRows(rows, req.Page, req.PageSize)
	return htmlutil.TableData{
		Rows:       paged,
		TotalItems: total,
	}, nil
}

func updatePerHostStatus(passed *bool, currentStatus string) string {
	if passed == nil {
		if currentStatus == "" {
			return results.StatusUnknown
		}
		return currentStatus
	}
	if !*passed {
		return results.StatusFailed
	}
	if currentStatus == "" || currentStatus == results.StatusUnknown {
		return results.StatusPassed
	}
	return currentStatus
}

type (
	metricsMode string

	metricsTableArgs struct {
		provider   *metricsDetailsProvider
		WorkflowID string
		TestType   string
		TestName   string
		Mode       metricsMode
	}
)

const (
	perHost metricsMode = "per-host"
	perTest metricsMode = "per-test"
)

// metricsColPermalink is a synthetic row field: stable element id suffix for #fragment targets.
const metricsColPermalink = "_metrics_permalink"

func metricsCopyLinkColumn() htmlutil.Column {
	return htmlutil.Column{
		ID:          metricsColPermalink,
		Field:       metricsColPermalink,
		Header:      "",
		Pinned:      true,
		Class:       "screentest-metrics-permalink-col",
		WrapContent: true, // avoids nve-text="truncate" on the cell, which collapsed the copy control to 0 width
		CopyValue:   func(any) string { return "" },
	}
}

func createColumns(mode metricsMode) []htmlutil.Column {
	linkCol := metricsCopyLinkColumn()
	switch mode {
	case perHost:
		return append([]htmlutil.Column{linkCol}, []htmlutil.Column{
			{ID: results.ColHostname, Header: "Hostname", Field: results.ColHostname},
			{ID: results.ColStatus, Header: "Status", Field: results.ColStatus, Filterable: true, FilterType: "select", EnumOptions: map[string]string{
				results.StatusPassed:  "Pass",
				results.StatusFailed:  "Fail",
				results.StatusUnknown: "Unknown",
			}},
		}...)
	default:
		return append([]htmlutil.Column{linkCol}, []htmlutil.Column{
			{ID: results.ColMetricName, Header: "Metric Name", Field: results.ColMetricName},
			{ID: results.ColMetricValue, Header: "Metric Value", Field: results.ColMetricValue},
			{ID: results.ColMetricUnit, Header: "Metric Unit", Field: results.ColMetricUnit},
			{ID: results.ColMetricPassed, Header: "Metric Passed", Field: results.ColMetricPassed, Filterable: true, FilterType: "select", EnumOptions: map[string]string{
				"true":               "Pass",
				"false":              "Fail",
				metricPassedFilterNA: "N/A",
			}},
			{ID: results.ColMetricExpectedValue, Header: "Metric Expected Value", Field: results.ColMetricExpectedValue},
			{ID: results.ColMetricThresholdMin, Header: "Metric Threshold Min", Field: results.ColMetricThresholdMin},
			{ID: results.ColMetricThresholdMax, Header: "Metric Threshold Max", Field: results.ColMetricThresholdMax},
			{ID: results.ColMetricValueDelta, Header: "Metric Value Delta", Field: results.ColMetricValueDelta},
		}...)
	}
}

// passedPtrToMetricBadge maps *bool (ScreentestMetric.Passed) to an nve-badge for the metrics table.
func passedPtrToMetricBadge(p *bool) resultStatusBadge {
	if p == nil {
		return resultStatusBadge{BadgeStatus: "pending", Label: "N/A"}
	}
	if *p {
		return resultStatusBadge{BadgeStatus: "finished", Label: "Pass"}
	}
	return resultStatusBadge{BadgeStatus: "failed", Label: "Fail"}
}

func metricPassedPtrToBadgeHTML(p *bool) template.HTML {
	b := passedPtrToMetricBadge(p)
	attr := ""
	if b.BadgeStatus != "" {
		attr = fmt.Sprintf(` status="%s"`, template.HTMLEscapeString(b.BadgeStatus))
	}
	return template.HTML(fmt.Sprintf(`<nve-badge%s size="sm">%s</nve-badge>`, attr, template.HTMLEscapeString(b.Label)))
}

func SafeMetricsTableID(workflowID, testType, testName string) string {
	return fmt.Sprintf("metrics-table-%s-%s-%s",
		htmlutil.SanitizeIDSegment(workflowID),
		htmlutil.SanitizeIDSegment(testType),
		htmlutil.SanitizeIDSegment(testName))
}

func metricsPermalinkSuffix(mode metricsMode, m map[string]any) string {
	switch mode {
	case perHost:
		host, _ := m[results.ColHostname].(string)
		if host == "" {
			return ""
		}
		sum := sha256.Sum256([]byte(host))
		return fmt.Sprintf("h%x", sum[:8])
	default:
		host, _ := m[results.ColHostname].(string)
		name, _ := m[results.ColMetricName].(string)
		val, _ := m[results.ColMetricValue].(string)
		var b strings.Builder
		b.WriteString(host)
		b.WriteByte(0)
		b.WriteString(name)
		b.WriteByte(0)
		b.WriteString(val)
		sum := sha256.Sum256([]byte(b.String()))
		return fmt.Sprintf("m%x", sum[:12])
	}
}

func metricsPermalinkFullID(tableID string, mode metricsMode, m map[string]any) string {
	tail := metricsPermalinkSuffix(mode, m)
	if tail == "" {
		return ""
	}
	return tableID + "-" + tail
}

func (m *Module) createMetricsTable(args *metricsTableArgs) (*htmlutil.Table, error) {
	var subAccordion *htmlutil.SubRowAccordion
	var subFormatter htmlutil.SubRowFormatter
	if args.Mode == perHost {
		subAccordion = &htmlutil.SubRowAccordion{
			Enabled: true,
			IDField: results.ColHostname,
		}

		parsedTemplate, err := template.New("metricsSubRowPartial").Funcs(htmlutil.Funcs(context.Background())).ParseFS(templateFS, "templates/screen_test_report_metrics_sub_row.html")
		if err != nil {
			return nil, fmt.Errorf("failed to parse metrics sub-row template: %w", err)
		}
		subFormatter = func(row any) template.HTML {
			return m.formatMetricsSubRow(parsedTemplate, row)
		}
	}
	possiblePageSizes := []int{25, 50, 100, 200}
	if args.provider.totalMetrics > 200 {
		possiblePageSizes = append(possiblePageSizes, args.provider.totalMetrics)
	}
	reportPath := fmt.Sprintf("/screen-test/report/%s/%s/%s", url.PathEscape(args.WorkflowID), url.PathEscape(args.TestType), url.PathEscape(args.TestName))
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               SafeMetricsTableID(args.WorkflowID, args.TestType, args.TestName),
		Name:             "screen-test-metrics-" + string(args.Mode),
		Title:            fmt.Sprintf("Detailed Report for %s %s", args.TestType, args.TestName),
		BasePath:         reportPath,
		Columns:          createColumns(args.Mode),
		EmptyPlaceholder: "No metrics recorded for this test.",
		PageSizes:        possiblePageSizes,
		SubRowAccordion:  subAccordion,
		SubRowFormatter:  subFormatter,
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			metricsColPermalink: func(value any) template.HTML {
				id, ok := value.(string)
				if !ok || id == "" {
					return template.HTML("")
				}
				escID := template.HTMLEscapeString(id)
				return template.HTML(fmt.Sprintf(
					`<span id="%s" data-metrics-copy-row-link data-metrics-row-anchor="%s" role="button" tabindex="0" aria-label="Copy link to this row" `+
						`><nve-icon-button container="flat" size="sm" icon-name="copy" tabindex="-1"></nve-icon-button></span>`,
					escID, escID,
				))
			},
			results.ColMetricUnit:          metricFieldPtrStringHTML,
			results.ColMetricExpectedValue: metricFieldPtrFloatHTML,
			results.ColMetricThresholdMin:  metricFieldPtrFloatHTML,
			results.ColMetricThresholdMax:  metricFieldPtrFloatHTML,
			results.ColMetricValueDelta:    metricFieldPtrFloatHTML,
			results.ColMetricPassed: func(value any) template.HTML {
				p, ok := value.(*bool)
				if !ok {
					return template.HTML("")
				}
				return metricPassedPtrToBadgeHTML(p)
			},
			results.ColStatus: func(value any) template.HTML {
				status, ok := value.(string)
				if !ok || status == "" {
					return template.HTML("")
				}
				b := resultStatusToBadge(status)
				attr := ""
				if b.BadgeStatus != "" {
					attr = fmt.Sprintf(` status="%s"`, template.HTMLEscapeString(b.BadgeStatus))
				}
				return template.HTML(fmt.Sprintf(`<nve-badge%s size="sm">%s</nve-badge>`, attr, template.HTMLEscapeString(b.Label)))
			},
		},
	}, args.provider)
}

type metricsTableResult struct {
	TableHTML template.HTML
	Results   *results.GetScreenTestReportsResult
	Mode      metricsMode
	Provider  *metricsDetailsProvider
}

// metricsTableFromRequest loads report data once, sets per-host vs per-test mode, and returns a table
// whose provider reuses that fetch in GetData for the same HTTP request
func (m *Module) metricsTableFromRequest(r *http.Request, args *metricsTableArgs) (*htmlutil.Table, *results.GetScreenTestReportsResult, error) {
	provider := &metricsDetailsProvider{
		resultsStore: m.resultsStore,
		workflowID:   args.WorkflowID,
		testType:     args.TestType,
		testName:     args.TestName,
	}
	opts := newMetricsReportsOptions(args.WorkflowID, args.TestType, args.TestName, nil)

	fetchedReports, err := m.resultsStore.GetScreenTestReports(r.Context(), opts)
	if err != nil {
		return nil, nil, err
	}
	provider.fetched = fetchedReports

	mode := perTest
	if fetchedReports != nil && len(fetchedReports.Reports) > 0 {
		r0 := fetchedReports.Reports[0]
		if r0.Hostname != "" && r0.Hostname != "*" {
			ms := r0.Metrics
			if len(ms) > 0 && ms[0] != nil && metricHostnameMeansPerHost(ms[0].Hostname) {
				mode = perHost
			}
		}
	}

	args.Mode = mode
	provider.mode = mode
	provider.totalMetrics = 0
	if fetchedReports != nil && len(fetchedReports.Reports) > 0 {
		provider.totalMetrics = metricsTableTotalRowHint(mode, fetchedReports.Reports[0].Metrics)
	}
	args.provider = provider

	table, err := m.createMetricsTable(args)
	if err != nil {
		return nil, nil, err
	}
	return table, fetchedReports, nil
}

func (m *Module) renderMetricsTableHTML(r *http.Request, args *metricsTableArgs) (*metricsTableResult, error) {
	table, results, err := m.metricsTableFromRequest(r, args)
	if err != nil {
		return nil, err
	}
	tableHTML, err := table.RenderWithRequest(r)
	if err != nil {
		return nil, err
	}
	return &metricsTableResult{
		TableHTML: tableHTML,
		Results:   results,
		Mode:      args.Mode,
		Provider:  args.provider,
	}, nil
}

type metricsPageResult struct {
	TableHTML            template.HTML
	ThroughputMatrixJSON template.JS
	ShowThroughputMatrix bool
}

func firstReportMetrics(res *results.GetScreenTestReportsResult, testName, testType string) ([]*results.ScreentestMetric, error) {
	if res == nil || len(res.Reports) == 0 {
		return nil, fmt.Errorf("no results or reports found for test %s of test type %s", testName, testType)
	}
	return res.Reports[0].Metrics, nil
}

func (m *Module) renderMetricsPage(r *http.Request, args metricsTableArgs) (metricsPageResult, error) {
	tableResult, err := m.renderMetricsTableHTML(r, &args)
	if err != nil {
		return metricsPageResult{}, fmt.Errorf("failed to render metrics table: %w", err)
	}
	if tableResult == nil {
		return metricsPageResult{}, fmt.Errorf("no table result found for test %s of test type %s", args.TestName, args.TestType)
	}

	metrics, err := firstReportMetrics(tableResult.Results, args.TestName, args.TestType)
	if err != nil {
		return metricsPageResult{}, err
	}

	// Build throughput matrix when metrics include rx_bits_per_second or tx_bits_per_second (e.g. IPERF3 MNST).
	// Each report in Reports should carry the same metric set; hostnames differ. We build the matrix from the first report’s metrics slice.
	showMatrix := metricsIncludeThroughput(metrics)
	throughputMatrixJSON := template.JS("{}")
	if showMatrix {
		tableID := SafeMetricsTableID(args.WorkflowID, args.TestType, args.TestName)
		prov := tableResult.Provider
		pageSize := prov.lastTableRequest.PageSize
		if pageSize < 1 {
			pageSize = defaultMetricsPageSize
		}
		statusFilter := ""
		if prov.lastTableRequest.Filters != nil {
			statusFilter = prov.lastTableRequest.Filters[results.ColStatus]
		}
		var orderedHostnames []string
		if tableResult.Mode == perHost {
			var rows []any
			if prov.perHostRowsBuilt != nil {
				rows = prov.perHostRowsBuilt
			} else {
				rows = buildPerHostMetricRowsFromMetrics(metrics, tableID)
			}
			rows = filterPerHostMetricRowsByStatus(rows, statusFilter)
			orderedHostnames = hostnamesFromPerHostRows(rows)
		}
		throughputMatrix := m.buildMultiNodeThroughputMatrix(metrics, tableID, orderedHostnames, pageSize)
		b, marshalErr := json.Marshal(throughputMatrix)
		if marshalErr != nil {
			// Only warn: page can still render the HTML table without the matrix chart.
			m.logger.Warn("failed to marshal throughput matrix", "error", marshalErr)
			showMatrix = false
		} else {
			throughputMatrixJSON = template.JS(string(b))
		}
	}

	return metricsPageResult{
		TableHTML:            tableResult.TableHTML,
		ThroughputMatrixJSON: throughputMatrixJSON,
		ShowThroughputMatrix: showMatrix,
	}, nil
}

type (
	metricsSubRowTemplateData struct {
		PanelData template.HTMLAttr
		HasRows   bool
		Rows      []metricsSubRowEntry
	}

	metricsSubRowEntry struct {
		Name         string
		Value        string
		Unit         string
		PassedHTML   template.HTML
		Expected     string
		ThresholdMin string
		ThresholdMax string
		Delta        string
	}
)

func (m *Module) formatMetricsSubRow(parsedTemplate *template.Template, row any) template.HTML {
	rowMap, ok := row.(map[string]any)
	var errMessage string
	if !ok {
		errMessage = "failed to get row map from metrics sub-row"
		m.logger.Error(errMessage, "row", row)
		return template.HTML(errMessage)
	}

	hostname, ok := rowMap[results.ColHostname].(string)
	if !ok || hostname == "" {
		errMessage = "failed to get hostname from metrics sub-row"
		m.logger.Error(errMessage, "row", row)
		return template.HTML(errMessage)
	}
	details, ok := rowMap["_subRow"].([]map[string]any)
	if !ok {
		errMessage = "failed to get details from metrics sub-row"
		m.logger.Error(errMessage, "row", row)
		return template.HTML(errMessage)
	}

	panelPayload, err := json.Marshal(map[string]any{"hostname": hostname, "metrics": details})
	if err != nil {
		errMessage = "failed to marshal metrics sub-row panel payload"
		m.logger.Error(errMessage, "hostname", hostname, "error", err)
		return template.HTML(errMessage)
	}

	rows := make([]metricsSubRowEntry, 0, len(details))
	for _, dm := range details {
		name, _ := dm[results.ColMetricName].(string)
		valText, _ := dm[results.ColMetricValue].(string)
		unitStr := metricDetailPtrString(dm[results.ColMetricUnit])
		passedPtr, _ := dm[results.ColMetricPassed].(*bool)
		rows = append(rows, metricsSubRowEntry{
			Name:         name,
			Value:        valText,
			Unit:         unitStr,
			PassedHTML:   metricPassedPtrToBadgeHTML(passedPtr),
			Expected:     metricDetailPtrFloat(dm[results.ColMetricExpectedValue]),
			ThresholdMin: metricDetailPtrFloat(dm[results.ColMetricThresholdMin]),
			ThresholdMax: metricDetailPtrFloat(dm[results.ColMetricThresholdMax]),
			Delta:        metricDetailPtrFloat(dm[results.ColMetricValueDelta]),
		})
	}
	data := metricsSubRowTemplateData{
		PanelData: template.HTMLAttr(html.EscapeString(string(panelPayload))),
		HasRows:   len(details) > 0,
		Rows:      rows,
	}

	var buf bytes.Buffer
	if err := parsedTemplate.ExecuteTemplate(&buf, "metricsSubRow", data); err != nil {
		errMessage = "failed to render metrics sub-row template"
		m.logger.Error(errMessage, "hostname", hostname, "error", err)
		return template.HTML(errMessage)
	}
	return template.HTML(buf.String())
}

func metricDetailPtrString(v any) string {
	p, ok := v.(*string)
	if !ok || p == nil {
		return ""
	}
	return *p
}

func metricDetailPtrFloat(v any) string {
	p, ok := v.(*float64)
	if !ok || p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

// metricFieldPtrStringHTML and metricFieldPtrFloatHTML format optional *string / *float64 metric fields
// for htmlutil tables; the default formatter uses %v on any, which prints pointer addresses.
func metricFieldPtrStringHTML(value any) template.HTML {
	return template.HTML(html.EscapeString(metricDetailPtrString(value)))
}

func metricFieldPtrFloatHTML(value any) template.HTML {
	return template.HTML(html.EscapeString(metricDetailPtrFloat(value)))
}

type (
	throughputMetricName string

	throughputMetric struct {
		MetricName    throughputMetricName `json:"metric_name"`
		ValueNumeric  *float64             `json:"value_numeric"`
		Unit          *string              `json:"unit"`
		Passed        *bool                `json:"passed"`
		ExpectedValue *float64             `json:"expected_value"`
		ThresholdMin  *float64             `json:"threshold_min"`
		ThresholdMax  *float64             `json:"threshold_max"`
		ValueDelta    *float64             `json:"value_delta"`
	}

	pairwiseHostnameThroughput struct {
		FromHostname string            `json:"from_hostname"`
		ToHostname   string            `json:"to_hostname"`
		Status       string            `json:"status"`
		Rx           *throughputMetric `json:"rx"`
		Tx           *throughputMetric `json:"tx"`
		// the metrics table row key
		PairHostname string `json:"pair_hostname,omitempty"`
		// matches the permalink span id for that row
		RowAnchorID string `json:"row_anchor_id,omitempty"`
		// TablePage / TablePageSize: which page contains this row
		TablePage     int `json:"table_page,omitempty"`
		TablePageSize int `json:"table_page_size,omitempty"`
	}
	multiNodeThroughputMatrix struct {
		Nodes []string `json:"nodes"`
		// Matrix: from hostname -> to hostname -> pairwise rx/tx throughput for that directed pair.
		Matrix map[string]map[string]*pairwiseHostnameThroughput `json:"matrix"`
	}
)

func (t throughputMetricName) String() string {
	return string(t)
}

const (
	rxMetric throughputMetricName = "rx_bits_per_second"
	txMetric throughputMetricName = "tx_bits_per_second"
)

func metricsIncludeThroughput(metrics []*results.ScreentestMetric) bool {
	rx := rxMetric.String()
	tx := txMetric.String()
	for _, m := range metrics {
		if m == nil {
			continue
		}
		if m.MetricName == rx || m.MetricName == tx {
			return true
		}
	}
	return false
}

func throughputMetricFromStore(metric *results.ScreentestMetric, name throughputMetricName) *throughputMetric {
	return &throughputMetric{
		MetricName:    name,
		ValueNumeric:  metric.ValueNumeric,
		Unit:          metric.Unit,
		Passed:        metric.Passed,
		ExpectedValue: metric.ExpectedValue,
		ThresholdMin:  metric.ThresholdMin,
		ThresholdMax:  metric.ThresholdMax,
		ValueDelta:    metric.ValueDelta,
	}
}

// updateThroughputCellStatus merges pass/fail from rx or tx: failure wins; pass promotes UNKNOWN → PASSED.
// When passed is nil, status stays UNKNOWN (do not infer pass from missing data).
// When one direction passes and the other failed, failed must win—never set PASSED over FAILED.
func updateThroughputCellStatus(cell *pairwiseHostnameThroughput, passed *bool) {
	if passed == nil {
		return
	}
	if !*passed {
		cell.Status = results.StatusFailed
		return
	}

	// if it's currently failed, dont change to passed
	if cell.Status == results.StatusFailed {
		return
	}
	if cell.Status == results.StatusUnknown {
		cell.Status = results.StatusPassed
	}
}

// buildMultiNodeThroughputMatrix builds a matrix of throughputs between nodes.
// The metrics list mixes pairwise and non-pairwise rows; we only use rx_bits_per_second and tx_bits_per_second
// whose hostname encodes "from → to" for a directed pair.
func (m *Module) buildMultiNodeThroughputMatrix(metrics []*results.ScreentestMetric, tableID string, orderedHostnames []string, pageSize int) *multiNodeThroughputMatrix {
	matrix := make(map[string]map[string]*pairwiseHostnameThroughput)
	nodes := make(map[string]bool)

	for _, metric := range metrics {
		// For pairwise hostname metrics, Hostname is "from → to"; other rows use a plain hostname or nil.
		if !metricHostnameMeansPerHost(metric.Hostname) {
			continue
		}
		// Only process rx_bits_per_second and tx_bits_per_second metrics.
		if metric.MetricName != rxMetric.String() && metric.MetricName != txMetric.String() {
			continue
		}

		pairwiseHostname := *metric.Hostname
		// Pairwise rows must contain the arrow delimiter; plain hostnames belong to other metric kinds.
		if !strings.ContainsRune(pairwiseHostname, '→') {
			m.logger.Warn("rx_bits_per_second or tx_bits_per_second metric is not a pairwise hostname metric", "metric", metric)
			continue
		}
		if metric.ValueNumeric == nil {
			m.logger.Warn("rx_bits_per_second or tx_bits_per_second metric has no value", "metric", metric)
			continue
		}

		parts := strings.Split(pairwiseHostname, "→")
		if len(parts) != 2 {
			m.logger.Warn("splitByArrow length is not 2, there should be only one arrow in the pairwise hostname", "splitByArrow", parts, "metric", metric)
			continue
		}
		// The pair key keeps whichever spelling the producer used, while node
		// rows and per-host metrics are stored folded, so the axes are folded
		// here to keep one report naming a host one way.
		fromHostname := parser.ShortHostname(strings.TrimSpace(parts[0]))
		toHostname := parser.ShortHostname(strings.TrimSpace(parts[1]))
		nodes[fromHostname] = true
		nodes[toHostname] = true

		if _, ok := matrix[fromHostname]; !ok {
			matrix[fromHostname] = make(map[string]*pairwiseHostnameThroughput)
		}

		cell := matrix[fromHostname][toHostname]
		if cell == nil {
			pairHost := strings.TrimSpace(pairwiseHostname)
			rowMap := map[string]any{results.ColHostname: pairHost}
			anchorID := metricsPermalinkFullID(tableID, perHost, rowMap)
			tp, tps := tablePage1BasedForHostname(orderedHostnames, pairHost, pageSize)
			cell = &pairwiseHostnameThroughput{
				FromHostname:  fromHostname,
				ToHostname:    toHostname,
				Status:        results.StatusUnknown,
				PairHostname:  pairHost,
				RowAnchorID:   anchorID,
				TablePage:     tp,
				TablePageSize: tps,
			}
			matrix[fromHostname][toHostname] = cell
		}

		switch metric.MetricName {
		case rxMetric.String():
			cell.Rx = throughputMetricFromStore(metric, rxMetric)
			updateThroughputCellStatus(cell, metric.Passed)
		case txMetric.String():
			cell.Tx = throughputMetricFromStore(metric, txMetric)
			updateThroughputCellStatus(cell, metric.Passed)
		}
	}

	// Stable node ordering for JSON and UI.
	nodesList := make([]string, 0, len(nodes))
	for node := range nodes {
		nodesList = append(nodesList, node)
	}
	sort.Strings(nodesList)

	return &multiNodeThroughputMatrix{Nodes: nodesList, Matrix: matrix}
}
