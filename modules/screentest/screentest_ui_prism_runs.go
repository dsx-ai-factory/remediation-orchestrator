// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

// UI endpoint for the PRISM Run Analysis list: GET /screen-test/prism-runs.

import (
	"context"
	"encoding/csv"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sliceutil"
)

// prismRunsPageSizes are the sizes the footer offers. Kept as a named var so a
// test can assert none exceeds the store's cap.
var prismRunsPageSizes = []int{25, 50, 100, prismTraceMaxPageSize}

const prismRunsBasePath = "/screen-test/prism-runs"

const prismNotAnalyzed = "NOT ANALYZED"

type prismRunsTableProvider struct {
	module *Module
}

func (p *prismRunsTableProvider) GetData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	if err := req.ValidateRegexFilters(ColPrismSummary, ColPrismRunID, ColPrismWorkflow, ColPrismHostnames); err != nil {
		return htmlutil.TableData{}, err
	}

	rows, total, err := p.module.runAnalysisStore.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
		Filters: PrismTraceFilters{
			Summary:  req.Filters[ColPrismSummary],
			RunID:    req.Filters[ColPrismRunID],
			Workflow: req.Filters[ColPrismWorkflow],
			Hostname: req.Filters[ColPrismHostnames],
			// The framework folds repeated filter_<id> params into one CSV string.
			Verdicts:  sliceutil.SplitAndTrim(req.Filters[ColPrismVerdict]),
			Statuses:  sliceutil.SplitAndTrim(req.Filters[ColPrismStatus]),
			TestTypes: sliceutil.SplitAndTrim(req.Filters[ColPrismTestType]),
		},
		SortBy:   req.SortColumn,
		SortDesc: req.SortDir == htmlutil.SortDesc,
		Page:     req.Page,
		PageSize: req.PageSize,
	})
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to list PRISM trace rows: %w", err)
	}

	out := make([]any, len(rows))
	for i, row := range rows {
		out[i] = map[string]any{
			ColPrismSummary:       row.SummaryID,
			ColPrismRunID:         row.RunID,
			ColPrismWorkflow:      row.WorkflowID,
			ColPrismHostnames:     row.Hostnames,
			ColPrismTestType:      row.TestType,
			ColPrismFailedTests:   fmt.Sprintf("%d/%d", row.FailedTests, row.TotalTests),
			ColPrismTimeline:      row,
			ColPrismVerdict:       row,
			ColPrismStatus:        row,
			ColPrismTestTimestamp: row.TestTimestamp,
		}
	}

	return htmlutil.TableData{Rows: out, TotalItems: total}, nil
}

// One table, so the badge and the CSV label cannot diverge.
var prismAnalysisStatusDisplay = map[string]struct{ Badge, Label string }{
	runAnalysisStatusPending:   {"pending", "Pending"},
	runAnalysisStatusRunning:   {"running", "Analyzing"},
	runAnalysisStatusCompleted: {"finished", "Analyzed"},
	runAnalysisStatusFailed:    {"failed", "Failed"},
}

// Keyed on status alone, so a colour never implies a recommendation.
func prismAnalysisStatusBadge(status string) template.HTML {
	display, ok := prismAnalysisStatusDisplay[status]
	if !ok {
		return template.HTML(fmt.Sprintf(`<nve-badge>%s</nve-badge>`, template.HTMLEscapeString(status)))
	}
	return template.HTML(fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`, display.Badge, display.Label))
}

func prismAnalysisStatusLabel(status string) string {
	if display, ok := prismAnalysisStatusDisplay[status]; ok {
		return display.Label
	}
	return status
}

func prismSummaryCopyValue(value any) string {
	summaryID, ok := value.(int64)
	if !ok || summaryID <= 0 {
		return ""
	}
	return strconv.FormatInt(summaryID, 10)
}

func prismChoiceCell(text string) template.HTML {
	return template.HTML(fmt.Sprintf(
		`<maestro-agent-choice choice="%s"></maestro-agent-choice>`,
		template.HTMLEscapeString(text)))
}

// Split out so a test can assert the column configuration directly; the table
// keeps its options private, so behaviour like Sortable is otherwise unreachable.
func prismRunsColumns() []htmlutil.Column {
	return []htmlutil.Column{
		{
			ID:                                   ColPrismSummary,
			Header:                               "Summary",
			Field:                                ColPrismSummary,
			Filterable:                           true,
			FilterType:                           "text",
			FilterDescription:                    htmlutil.RegexFilterDescription,
			Width:                                "130px",
			ShowCopyButtonWithFullContentTooltip: true,
			CopyValue:                            prismSummaryCopyValue,
			Href: func(row any) string {
				cells, ok := row.(map[string]any)
				if !ok {
					return ""
				}
				summaryID := prismSummaryCopyValue(cells[ColPrismSummary])
				if summaryID == "" {
					return ""
				}
				return prismRunsBasePath + "/" + summaryID
			},
		},
		{
			ID:                                   ColPrismRunID,
			Header:                               "Run ID",
			Field:                                ColPrismRunID,
			Filterable:                           true,
			FilterType:                           "text",
			FilterDescription:                    htmlutil.RegexFilterDescription,
			ShowCopyButtonWithFullContentTooltip: true,
		},
		{
			ID:                                   ColPrismWorkflow,
			Header:                               "Workflow",
			Field:                                ColPrismWorkflow,
			Sortable:                             true,
			Filterable:                           true,
			FilterType:                           "text",
			FilterDescription:                    htmlutil.RegexFilterDescription,
			ShowCopyButtonWithFullContentTooltip: true,
			Href: func(row any) string {
				cells, ok := row.(map[string]any)
				if !ok {
					return ""
				}
				workflowID, _ := cells[ColPrismWorkflow].(string)
				if workflowID == "" {
					return ""
				}
				return "/screen-test/report/" + url.PathEscape(workflowID)
			},
		},
		{
			ID:                ColPrismHostnames,
			Header:            "Hostnames",
			Field:             ColPrismHostnames,
			Filterable:        true,
			FilterType:        "text",
			Width:             "150px",
			FilterDescription: "Regex, matches any node in the run's group",
		},
		{
			ID:                ColPrismTestType,
			Header:            "Test type",
			Field:             ColPrismTestType,
			Filterable:        true,
			FilterType:        "select",
			EnumOptions:       prismTestTypeFilterOptions,
			MultiSelectFilter: true,
			Width:             "110px",
		},
		{ID: ColPrismFailedTests, Header: "Fails", Field: ColPrismFailedTests, Width: "90px"},
		{
			ID:         ColPrismTimeline,
			HeaderHTML: prismTimelineColumnHeader(),
			Field:      ColPrismTimeline,
			Width:      "170px",
			// The strip has to stretch the cell wrapper, and "timeline" is not a
			// unique column id across the app, so the CSS keys on this class.
			Class: prismTimelineColClass,
		},
		{
			ID:                ColPrismStatus,
			Header:            "PRISM status",
			Field:             ColPrismStatus,
			Filterable:        true,
			FilterType:        "select",
			MultiSelectFilter: true,
			EnumOptions:       prismStatusFilterOptions,
			MinWidth:          "130px",
		},
		{
			ID:       ColPrismTestTimestamp,
			Header:   "Test timestamp",
			Field:    ColPrismTestTimestamp,
			Sortable: true,
			Width:    htmlutil.TimestampColumnWidth,
		},
		{
			ID:                ColPrismVerdict,
			Header:            "Choice",
			Field:             ColPrismVerdict,
			Filterable:        true,
			FilterType:        "select",
			MultiSelectFilter: true,
			EnumOptions:       prismVerdictFilterOptions,
			// Stretches to clear HOLD_FOR_INVESTIGATION, the longest value.
			MinWidth: "190px",
		},
	}
}

func (m *Module) createPrismRunsTable() (*htmlutil.Table, error) {
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:        "prism-runs-table",
		BasePath:  prismRunsBasePath,
		PageSizes: prismRunsPageSizes,
		Columns:   prismRunsColumns(),
		ExportFormats: []htmlutil.ExportFormat{
			{
				Format: "CSV",
				Options: []htmlutil.ExportOption{
					// "#" makes the table resubmit the current URL's filters; the
					// bare path exports the whole table.
					{Label: "Filtered", URL: "#"},
					{Label: "Full", URL: prismRunsBasePath + "?format=csv"},
				},
			},
		},
		DefaultSort: &htmlutil.SortOption{
			Column:    ColPrismTestTimestamp,
			Direction: htmlutil.SortDesc,
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			ColPrismSummary: func(value any) template.HTML {
				summaryID := prismSummaryCopyValue(value)
				if summaryID == "" {
					return subRowMuted("—")
				}
				return template.HTML("#" + summaryID)
			},
			ColPrismTimeline: func(value any) template.HTML {
				row, ok := value.(*PrismTraceRow)
				if !ok || row == nil {
					return subRowMuted("—")
				}
				return prismTimelineCell(prismTimelineDots(row))
			},
			ColPrismTestTimestamp: func(value any) template.HTML {
				if t, ok := value.(time.Time); ok {
					return htmlutil.RenderTime(t)
				}
				return subRowMuted("—")
			},
			ColPrismHostnames: func(value any) template.HTML {
				hostnames, _ := value.([]string)
				if len(hostnames) == 0 {
					return subRowMuted("—")
				}
				var b strings.Builder
				fmt.Fprintf(&b, `<maestro-clamp max-height="%d"><div nve-layout="column gap:xs" style="padding:5px 0">`, cellClampMaxHeight)
				for _, h := range hostnames {
					fmt.Fprintf(&b, `<span nve-text="body sm" style="white-space:nowrap">%s</span>`, template.HTMLEscapeString(h))
				}
				b.WriteString(`</div></maestro-clamp>`)
				return template.HTML(b.String())
			},
			ColPrismVerdict: func(value any) template.HTML {
				row, ok := value.(*PrismTraceRow)
				if !ok || row == nil || row.AnalysisStatus == nil {
					return prismChoiceCell(prismNotAnalyzed)
				}
				if row.Recommendation == nil {
					return subRowMuted("—")
				}
				return prismChoiceCell(*row.Recommendation)
			},
			ColPrismStatus: func(value any) template.HTML {
				row, ok := value.(*PrismTraceRow)
				if !ok || row == nil || row.AnalysisStatus == nil {
					return subRowMuted("—")
				}
				return prismAnalysisStatusBadge(*row.AnalysisStatus)
			},
		},
	}, &prismRunsTableProvider{module: m})
}

var prismVerdictFilterOptions = map[string]string{
	RunRecommendationRetest:           "Retest",
	RunRecommendationEscalateHardware: "Escalate hardware",
	RunRecommendationHold:             "Hold for investigation",
	PrismTraceFilterNoVerdict:         "No verdict",
}

// Multi-select: deselecting everything means all.
var prismTestTypeFilterOptions = map[string]string{
	results.TestTypeSNST:    "SNST",
	results.TestTypeMNST:    "MNST",
	results.TestTypeMRST:    "MRST",
	results.TestTypeWLST:    "WLST",
	results.TestTypeUnknown: "UNKNOWN",
}

var prismStatusFilterOptions = map[string]string{
	runAnalysisStatusRunning:   "Analyzing",
	runAnalysisStatusCompleted: "Analyzed",
	runAnalysisStatusFailed:    "Failed",
}

// prismEnabled reports the master PRISM kill-switch, which words the banner
// explaining why the verdict columns are empty.
func (m *Module) prismEnabled() bool {
	return m.config.FailureClassificationEnabled
}

func (m *Module) handlePrismRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if r.URL.Query().Get("format") == "csv" {
		filters, filterErr := prismRunsExportFilters(r)
		if filterErr != nil {
			http.Error(w, filterErr.Error(), http.StatusBadRequest)
			return
		}
		m.exportPrismRunsCSV(w, r, filters,
			r.URL.Query().Get("sort"), r.URL.Query().Get("dir") == string(htmlutil.SortDesc))
		return
	}

	// The page has three states, and only one of them is the table on its own.
	avail, err := m.runAnalysisStore.GetPrismTraceAvailability(ctx)
	if err != nil {
		m.logger.ErrorContext(ctx, "PRISM runs: failed to check availability", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to load PRISM runs")
		return
	}
	if !avail.HasRows {
		page, renderErr := htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/screen_test_prism_runs.html", htmlutil.MapPage{
			"Title": "PRISM Run Analysis",
		})
		if renderErr != nil {
			m.logger.ErrorContext(ctx, "PRISM runs: failed to render the empty state", "error", renderErr)
			htmlutil.WriteInternalServerError(w, r, "Failed to render page")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
		return
	}

	table, err := m.createPrismRunsTable()
	if err != nil {
		m.logger.ErrorContext(ctx, "PRISM runs: failed to build the table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render page")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/screen_test_prism_runs.html", htmlutil.MapPage{
			"Title":  "PRISM Run Analysis",
			"Table":  tableHTML,
			"Legend": prismTimelineLegendDropdown(),
			// Banner inputs. Both are needed: a cluster that ran PRISM and then
			// disabled it keeps old verdicts, so NoAnalyses alone misses it.
			"NoAnalyses":    !avail.HasAnalyses,
			"PrismDisabled": !m.prismEnabled(),
		})
	}

	table.CreateHandler(pageRenderer)(w, r)
}

// prismStatusExportValue and prismChoiceExportValue render the two cells whose
// value is the whole row, for the CSV export.
func prismStatusExportValue(row *PrismTraceRow) string {
	if row == nil || row.AnalysisStatus == nil {
		return ""
	}
	return prismAnalysisStatusLabel(*row.AnalysisStatus)
}

func prismChoiceExportValue(row *PrismTraceRow) string {
	switch {
	case row == nil:
		return ""
	case row.AnalysisStatus == nil:
		return prismNotAnalyzed
	case row.Recommendation == nil:
		return ""
	default:
		return *row.Recommendation
	}
}

// prismRunsExportFilters rebuilds the filters htmlutil would have parsed, since
// the export runs neither parseRequest nor the provider. A multi-select submits
// REPEATED filter_<id> params, and the regexes are checked here because
// ValidateRegexFilters does not run on this path.
func prismRunsExportFilters(r *http.Request) (PrismTraceFilters, error) {
	q := r.URL.Query()
	filters := PrismTraceFilters{
		Summary:   q.Get("filter_" + ColPrismSummary),
		RunID:     q.Get("filter_" + ColPrismRunID),
		Workflow:  q.Get("filter_" + ColPrismWorkflow),
		Hostname:  q.Get("filter_" + ColPrismHostnames),
		Verdicts:  sliceutil.SplitAndTrim(strings.Join(q["filter_"+ColPrismVerdict], ",")),
		Statuses:  sliceutil.SplitAndTrim(strings.Join(q["filter_"+ColPrismStatus], ",")),
		TestTypes: sliceutil.SplitAndTrim(strings.Join(q["filter_"+ColPrismTestType], ",")),
	}

	for _, f := range []struct{ name, pattern string }{
		{ColPrismSummary, filters.Summary},
		{ColPrismRunID, filters.RunID},
		{ColPrismWorkflow, filters.Workflow},
		{ColPrismHostnames, filters.Hostname},
	} {
		if f.pattern == "" {
			continue
		}
		if _, err := regexp.Compile(f.pattern); err != nil {
			return PrismTraceFilters{}, fmt.Errorf("invalid regex in %s filter: %w", f.name, err)
		}
	}
	return filters, nil
}

var prismRunsCSVHeaders = []string{
	"Summary", "Run ID", "Workflow", "Hostnames", "Test type",
	"Fails", "PRISM status", "Test timestamp", "Choice",
}

// exportPrismRunsCSV streams every matching row, paging through the store's
// normal bound so memory stays flat and nothing is truncated.
func (m *Module) exportPrismRunsCSV(w http.ResponseWriter, r *http.Request, filters PrismTraceFilters, sortBy string, sortDesc bool) {
	ctx := r.Context()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="prism-runs.csv"`)
	w.Header().Set("Cache-Control", "no-cache")

	csvWriter := csv.NewWriter(w)
	flush := func() {
		csvWriter.Flush()
		if err := csvWriter.Error(); err != nil {
			m.logger.ErrorContext(ctx, "PRISM runs CSV export: flush failed", "error", err)
		}
	}

	if err := csvWriter.Write(prismRunsCSVHeaders); err != nil {
		http.Error(w, "Failed to export PRISM runs", http.StatusInternalServerError)
		return
	}

	rowNum, total := 0, 0
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			m.logger.Info("PRISM runs CSV export: client disconnected", "err", err, "rowsWritten", rowNum)
			flush()
			return
		}

		rows, pageTotal, err := m.runAnalysisStore.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
			Filters:  filters,
			SortBy:   sortBy,
			SortDesc: sortDesc,
			Page:     page,
			PageSize: prismTraceMaxPageSize,
		})
		if err != nil {
			m.logger.Error("PRISM runs CSV export failed", "err", err, "rowsWritten", rowNum)
			if rowNum == 0 {
				http.Error(w, "Failed to export PRISM runs", http.StatusInternalServerError)
				return
			}
			errRow := make([]string, len(prismRunsCSVHeaders))
			errRow[0] = "ERROR"
			errRow[1] = fmt.Sprintf("export interrupted after %d rows", rowNum)
			if writeErr := csvWriter.Write(errRow); writeErr != nil {
				m.logger.Error("PRISM runs CSV export: error row write failed", "err", writeErr)
			}
			flush()
			return
		}

		if page == 1 {
			total = pageTotal
		}

		for _, row := range rows {
			rowNum++
			if writeErr := csvWriter.Write([]string{
				strconv.FormatInt(row.SummaryID, 10),
				htmlutil.CSVText(row.RunID),
				htmlutil.CSVText(row.WorkflowID),
				htmlutil.CSVText(strings.Join(row.Hostnames, ", ")),
				htmlutil.CSVText(row.TestType),
				htmlutil.CSVText(fmt.Sprintf("%d/%d", row.FailedTests, row.TotalTests)),
				htmlutil.CSVText(prismStatusExportValue(row)),
				row.TestTimestamp.Format(time.RFC3339),
				htmlutil.CSVText(prismChoiceExportValue(row)),
			}); writeErr != nil {
				m.logger.Error("PRISM runs CSV export: write failed", "err", writeErr, "rowsWritten", rowNum)
				flush()
				return
			}
		}

		// The empty page is the terminator. The count only saves the last query
		// when the total lands on an exact page multiple, and being a page-1
		// snapshot it can end the walk early if rows are inserted mid-export.
		if len(rows) == 0 || rowNum >= total {
			flush()
			return
		}
		flush()
	}
}

// Must match the useSharedTooltip registration in the page template.
const prismTimelineTooltipID = "prism-timeline-tooltip"

type prismDot struct {
	Status string
	Title  string
}

// The nve-dot enum has no "muted" member; "ignored" is its documented value for
// an intentional skip. "unknown" is avoided because Elements renders it
// near-black, which would make a missing analysis the loudest mark in the row.
const (
	prismDotClean   = "finished"
	prismDotErrored = "failed"
	prismDotSkipped = "ignored"
	prismDotUnknown = "ignored"
	prismDotRunning = "running"
	prismDotWarning = "warning"
)

// prismFanOutParts lists every non-zero fan-out bucket, classified first so
// the healthy count leads. One part means a single-bucket caption elsewhere
// owns the copy; two or more are joined verbatim.
func prismFanOutParts(agent, agentErrors, unclassifiable, budgetExhausted, unsettled int32) []string {
	var parts []string
	if agent > 0 {
		parts = append(parts, fmt.Sprintf("%d classified", agent))
	}
	if agentErrors > 0 {
		parts = append(parts, fmt.Sprintf("%d errored", agentErrors))
	}
	if unclassifiable > 0 {
		parts = append(parts, fmt.Sprintf("%d unclassifiable", unclassifiable))
	}
	if budgetExhausted > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped on budget", budgetExhausted))
	}
	if unsettled > 0 {
		parts = append(parts, fmt.Sprintf("%d without a category", unsettled))
	}
	return parts
}

// The detail rail's prismRailStages pairs captions to these branches by order —
// reordering or adding branches requires updating it in lockstep.
func prismTimelineDots(row *PrismTraceRow) [5]prismDot {
	failures, regex := row.FailureCount, row.RegexCount
	agent, agentErrors := row.AgentCount, row.AgentErrorCount
	budgetExhausted, unclassifiable := row.BudgetExhaustedCount, row.UnclassifiableCount

	var dots [5]prismDot

	if failures == 0 {
		dots[0] = prismDot{prismDotSkipped, "parse — no failures"}
	} else {
		dots[0] = prismDot{prismDotClean, fmt.Sprintf("parse — %d failures", failures)}
	}

	// Matching nothing is an outcome, not a skip: the pre-classifier still ran.
	switch {
	case failures == 0:
		dots[1] = prismDot{prismDotSkipped, "regex — nothing to match"}
	case regex == 0:
		dots[1] = prismDot{prismDotClean, fmt.Sprintf("regex — 0 of %d matched", failures)}
	default:
		dots[1] = prismDot{prismDotClean, fmt.Sprintf("regex — %d of %d matched", regex, failures)}
	}

	// Errors belong to the stage that produced them, not to deliberation.
	// With several non-zero buckets the caption lists every one — first-match
	// ladders here silenced whichever bucket lost the priority race.
	fanOut := prismFanOutParts(agent, agentErrors, unclassifiable, budgetExhausted, row.UnsettledCount)
	switch {
	case len(fanOut) > 1:
		status := prismDotWarning
		if agentErrors > 0 {
			status = prismDotErrored
		}
		dots[2] = prismDot{status, "agent fan-out — " + strings.Join(fanOut, ", ")}
	case agentErrors > 0:
		dots[2] = prismDot{prismDotErrored, fmt.Sprintf("agent fan-out — %d errored", agentErrors)}
	case unclassifiable > 0:
		dots[2] = prismDot{prismDotWarning, fmt.Sprintf("agent fan-out — %d unclassifiable", unclassifiable)}
	case agent > 0:
		dots[2] = prismDot{prismDotClean, fmt.Sprintf("agent fan-out — %d classified", agent)}
	case budgetExhausted > 0:
		dots[2] = prismDot{prismDotSkipped, fmt.Sprintf("agent fan-out — %d skipped on budget", budgetExhausted)}
	case failures == 0:
		dots[2] = prismDot{prismDotSkipped, "agent fan-out — nothing to classify"}
	case regex == failures:
		dots[2] = prismDot{prismDotSkipped, "agent fan-out — not needed, regex matched every failure"}
	case row.UnsettledCount > 0:
		// Rows exist but carry no category: still in flight (regex_unmatched,
		// agent_running) or terminally gave up at the cap (agent_capped).
		dots[2] = prismDot{prismDotSkipped, fmt.Sprintf("agent fan-out — not classified, %d without a category", row.UnsettledCount)}
	default:
		// No classification row. Usually the classifier flags are off for the
		// cluster, in which case nothing further is coming — so this must not
		// claim the work is merely pending.
		dots[2] = prismDot{prismDotSkipped, "agent fan-out — failures not classified"}
	}

	switch {
	case row.AnalysisStatus == nil:
		dots[3] = prismDot{prismDotUnknown, "deliberation — no analysis"}
	case *row.AnalysisStatus == runAnalysisStatusFailed:
		dots[3] = prismDot{prismDotErrored, "deliberation — analysis failed"}
	case *row.AnalysisStatus == runAnalysisStatusRunning:
		dots[3] = prismDot{prismDotRunning, "deliberation — in progress"}
	case *row.AnalysisStatus == runAnalysisStatusPending:
		dots[3] = prismDot{prismDotRunning, "deliberation — queued"}
	case failures == 0:
		dots[3] = prismDot{prismDotSkipped, "deliberation — skipped, no failures"}
	default:
		dots[3] = prismDot{prismDotClean, "deliberation — clean"}
	}

	// Green for any verdict: who wrote it is a tooltip detail, not a colour, so
	// blue is left meaning only "in progress" anywhere on the strip.
	switch {
	// The empty-string arm is unreachable from the DB (schema/161 CHECKs the
	// recommendation set; empties are stored NULL) and only mirrors the
	// verdict pill's guard so the two can never disagree.
	case row.AnalysisStatus == nil || row.Recommendation == nil || *row.Recommendation == "":
		dots[4] = prismDot{prismDotUnknown, "verdict — no verdict recorded"}
	case row.AgentDecided:
		dots[4] = prismDot{prismDotClean, "verdict written — agent-decided"}
	default:
		dots[4] = prismDot{prismDotClean, "verdict written — by rule, no agent"}
	}

	return dots
}

// The dots sit on a hairline rail because five unconnected marks read as
// scattered state rather than one pipeline. nve-steps is the closer Elements
// component but is built for labelled workflows and will not fit a table cell.
func prismTimelineCell(dots [5]prismDot) template.HTML {
	var label strings.Builder
	var strip strings.Builder

	strip.WriteString(`<div class="prism-timeline">`)
	for i, dot := range dots {
		fmt.Fprintf(&strip,
			`<span class="prism-timeline-stage" interestfor="%s" data-tooltip-content="%s"><nve-dot status="%s" size="md"></nve-dot></span>`,
			prismTimelineTooltipID, template.HTMLEscapeString(dot.Title), dot.Status)
		if i > 0 {
			label.WriteString("; ")
		}
		label.WriteString(dot.Title)
	}
	strip.WriteString(`</div>`)

	return template.HTML(fmt.Sprintf(
		`<div class="prism-timeline-cell" role="img" aria-label="%s">%s</div>`,
		template.HTMLEscapeString(label.String()), strip.String()))
}

var prismTimelineStageNames = []string{
	"parse", "regex", "agent fan-out", "deliberation", "verdict",
}

// Swatches are real nve-dot elements so the legend cannot drift from the strip.
var prismTimelineLegend = []struct{ Status, Meaning string }{
	{prismDotClean, "stage completed"},
	{prismDotErrored, "stage ran and failed"},
	{prismDotWarning, "ran but did not classify every failure"},
	{prismDotSkipped, "skipped, short-circuited, or not classified"},
	{prismDotRunning, "analysis still running"},
}

// Stays deliberately small: the table renders DisplayHeader() into the
// hide-columns menu as well as the header row, so any id placed here appears
// twice and popovertarget binds to whichever comes first. The legend itself
// therefore lives in the page template.
func prismTimelineColumnHeader() template.HTML {
	return template.HTML(`<span nve-layout="row gap:xs align:vertical-center">Timeline` +
		`<nve-icon-button container="flat" icon-name="information-circle-stroke"` +
		` aria-label="Timeline info" popovertarget="` + prismTimelineLegendID + `"` +
		` style="cursor: help; --color: var(--nve-sys-text-muted-color);"></nve-icon-button></span>`)
}

const prismTimelineLegendID = "prism-timeline-info-dropdown"

// Page CSS targets this rather than the column id, which other tables also use.
const prismTimelineColClass = "prism-timeline-col"

func prismTimelineLegendDropdown() template.HTML {
	var sb strings.Builder
	fmt.Fprintf(&sb, `<nve-dropdown id="%s"><nve-card style="width: max-content;">`, prismTimelineLegendID)
	sb.WriteString(`<nve-card-content nve-layout="column gap:sm">
      <p nve-text="body sm"><strong>Timeline</strong> shows how far a run got through the PRISM pipeline.</p>
      <div nve-text="body sm">Stages, left to right: <strong>`)
	sb.WriteString(template.HTMLEscapeString(strings.Join(prismTimelineStageNames, " · ")))
	sb.WriteString(`</strong></div>
      <div nve-text="body sm">
        Dot colours:
        <table class="prism-legend mt-1 ml-2">`)
	for _, item := range prismTimelineLegend {
		fmt.Fprintf(&sb,
			`<tr><td><nve-dot status="%s" size="md"></nve-dot></td><td>%s</td></tr>`,
			item.Status, template.HTMLEscapeString(item.Meaning))
	}
	sb.WriteString(`
        </table>
      </div>
      <p nve-text="body sm muted">Hover any dot for that stage's counts.</p>
    </nve-card-content></nve-card></nve-dropdown>`)
	return template.HTML(sb.String())
}
