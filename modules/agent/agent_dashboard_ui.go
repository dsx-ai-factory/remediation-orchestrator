// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// createDashboardTable creates the table configuration for the dashboard
// It dynamically discovers choice columns from the data.
func (mod *Module) createDashboardTable(ctx context.Context) (*htmlutil.Table, error) {
	// Discover unique choices from the data
	choices, err := mod.indexStore.GetDistinctChoices(ctx)
	if err != nil {
		mod.logger.Warn("Failed to get distinct choices, using empty list", "error", err)
		choices = []string{}
	}

	// Build base columns
	columns := []htmlutil.Column{
		{
			ID:       "day",
			Header:   "Date",
			Field:    "day",
			Sortable: false,
			Width:    htmlutil.TimestampDateWithoutTimeColumnWidth,
		},
		{
			ID:                "tool_path",
			Header:            "Tool Path",
			Field:             "tool_path",
			Sortable:          false,
			Filterable:        true,
			FilterType:        "text",
			FilterDescription: htmlutil.RegexFilterDescription,
			WrapContent:       true,
			Class:             "agent-dashboard-tool-path-column",
			Width:             "minmax(0, 1fr)",
		},
		{
			ID:       "total_count",
			Header:   "Total",
			Field:    "total_count",
			Sortable: false,
			Width:    "70px",
		},
	}

	// Add a column for each discovered choice
	for _, choice := range choices {
		columns = append(columns, htmlutil.Column{
			ID:         "choice_" + strings.ToLower(choice),
			Header:     choice,
			HeaderHTML: template.HTML(fmt.Sprintf(`<maestro-agent-choice choice="%s"></maestro-agent-choice>`, template.HTMLEscapeString(choice))),
			Field:      "choice_" + strings.ToLower(choice),
			Sortable:   false,
			Width:      "120px",
		})
	}

	opts := htmlutil.TableOptions{
		ID:        "agent-dashboard-table",
		Title:     "Agent Tool Call Paths",
		BasePath:  "/dashboards/agents",
		PageSizes: []int{25, 50, 100, 200},
		DefaultSort: &htmlutil.SortOption{
			Column:    "total_count",
			Direction: htmlutil.SortDesc,
		},
		Columns:           columns,
		FieldFormatters:   mod.createDashboardTableFormatters(choices),
		ExtraFilterParams: []string{"period"},
		ExtraQueryParams:  []string{router.TenantQueryParam},
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return mod.getDashboardTableData(ctx, req, choices)
	})

	return htmlutil.NewTable(opts, dataProvider)
}

// createDashboardTableFormatters returns custom formatters for dashboard table columns
func (mod *Module) createDashboardTableFormatters(choices []string) map[string]htmlutil.FieldFormatter {
	formatters := map[string]htmlutil.FieldFormatter{
		"day": func(value any) template.HTML {
			val, ok := value.(time.Time)
			if !ok || val.IsZero() {
				return template.HTML("")
			}
			return htmlutil.RenderDate(val)
		},
		"tool_path":   formatToolPath,
		"total_count": formatBoldCount,
	}

	// Add a formatter for each choice column
	for _, choice := range choices {
		choiceLower := strings.ToLower(choice)
		formatters["choice_"+choiceLower] = formatChoiceCount
	}

	return formatters
}

// formatChoiceCount formats a choice count value
func formatChoiceCount(value any) template.HTML {
	count := 0
	switch v := value.(type) {
	case int:
		count = v
	case int64:
		count = int(v)
	case float64:
		count = int(v)
	}

	if count == 0 {
		return template.HTML(`<span nve-text="muted">0</span>`)
	}

	return template.HTML(fmt.Sprintf(`<span nve-text="medium">%d</span>`, count))
}

// formatBoldCount formats a count as bold text
func formatBoldCount(value any) template.HTML {
	return template.HTML(fmt.Sprintf(`<span nve-text="bold">%v</span>`, value))
}

// toolPathWithDescriptions holds a tool path and its tool descriptions for formatting.
type toolPathWithDescriptions struct {
	Path         string
	Descriptions map[string]string
	ChoiceCounts map[string]int
}

// formatToolPath formats a tool path string into styled tags with tooltips.
// Uses the maestro-tool-tag web component which handles tooltip display.
func formatToolPath(value any) template.HTML {
	var path string
	var descriptions map[string]string
	var choiceCounts map[string]int

	// Handle both simple string and struct with descriptions
	switch v := value.(type) {
	case toolPathWithDescriptions:
		path = v.Path
		descriptions = v.Descriptions
		choiceCounts = v.ChoiceCounts
	case string:
		path = v
	default:
		path = fmt.Sprintf("%v", value)
	}

	if path == "" {
		return template.HTML(`<span nve-text="muted">-</span>`)
	}
	parts := strings.Split(path, " -> ")
	var sb strings.Builder
	sb.WriteString(`<div nve-layout="row gap:xxs align:vertical-center" style="min-width: 0; max-width: 100%; display: flex; flex-wrap: wrap">`)
	for i, part := range parts {
		isLast := i == len(parts)-1
		isChoose := strings.EqualFold(part, "choose")

		// For "choose", use success badge to indicate complete path
		if isChoose {
			sb.WriteString(`<nve-badge status="finished">choose</nve-badge>`)
		} else {
			// Use maestro-agent-tool-tag component with color and optional tooltip
			color := colorForTool(part)
			if desc, ok := descriptions[part]; ok && desc != "" {
				fmt.Fprintf(&sb, `<maestro-agent-tool-tag name="%s" color="%s" description="%s"></maestro-agent-tool-tag>`,
					template.HTMLEscapeString(part), color, template.HTMLEscapeString(desc))
			} else {
				fmt.Fprintf(&sb, `<maestro-agent-tool-tag name="%s" color="%s" readonly></maestro-agent-tool-tag>`,
					template.HTMLEscapeString(part), color)
			}
		}

		if !isLast {
			sb.WriteString(`<nve-icon name="arrow" direction="right" size="sm"></nve-icon>`)
		}

		// If this is the last node and it's not "choose", check for TIMEOUT
		if isLast && !isChoose && choiceCounts != nil && choiceCounts["TIMEOUT"] > 0 {
			sb.WriteString(`<nve-icon name="arrow" direction="right" size="sm"></nve-icon>`)
			sb.WriteString(`<nve-badge status="failed">TIMEOUT</nve-badge>`)
		}
	}
	sb.WriteString(`</div>`)
	return template.HTML(sb.String())
}

// getDashboardTableData provides data for the dashboard table
func (mod *Module) getDashboardTableData(ctx context.Context, req htmlutil.TableRequest, choices []string) (htmlutil.TableData, error) {
	if err := req.ValidateRegexFilters("tool_path"); err != nil {
		return htmlutil.TableData{}, err
	}

	start, end := periodToTimeRange(req.Filters["period"])
	opts := ToolPathStatsOptions{
		Page:      req.Page,
		PageSize:  req.PageSize,
		StartDate: &start,
		EndDate:   &end,
		ToolPath:  req.Filters["tool_path"],
	}

	result, err := mod.indexStore.GetToolPathStats(ctx, opts)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get tool path stats: %w", err)
	}

	rows := make([]any, len(result.Stats))
	for i, stat := range result.Stats {
		row := map[string]any{
			"day": stat.Day,
			"tool_path": toolPathWithDescriptions{
				Path:         stat.ToolPath,
				Descriptions: stat.ToolDescriptions,
				ChoiceCounts: stat.ChoiceCounts,
			},
			"total_count": stat.TotalCount,
		}

		// Flatten the choice_counts map into individual columns
		for _, choice := range choices {
			choiceLower := strings.ToLower(choice)
			if count, ok := stat.ChoiceCounts[choice]; ok {
				row["choice_"+choiceLower] = count
			} else {
				row["choice_"+choiceLower] = 0
			}
		}

		rows[i] = row
	}

	return htmlutil.TableData{
		Rows:       rows,
		TotalItems: result.TotalCount,
	}, nil
}

// getDashboardHandler displays the agent dashboard with aggregated statistics
func (mod *Module) getDashboardHandler(w http.ResponseWriter, r *http.Request) {
	if mod.indexStore == nil {
		htmlutil.WriteServiceUnavailable(w, r, "Agent index store is not configured")
		return
	}
	r = router.RequestWithTenantQuery(r)

	table, err := mod.createDashboardTable(r.Context())
	if err != nil {
		mod.logger.ErrorContext(r.Context(), "failed to create dashboard table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to create dashboard table")
		return
	}

	handler := table.CreateHandler(func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/agents_dashboard.html", htmlutil.MapPage{
			"Title":           "Agent Dashboard",
			"PageDescription": "Agent workflow performance and tool usage",
			"TableHTML":       tableHTML,
			"LastUpdated":     time.Now(),
		})
	})

	handler(w, r)
}

// DurationStatsResponse represents the JSON response for the duration stats API
type DurationStatsResponse struct {
	Timestamps  []time.Time `json:"timestamps"`
	MeanMinutes []float64   `json:"mean_minutes"`
	P50Minutes  []float64   `json:"p50_minutes"`
	P90Minutes  []float64   `json:"p90_minutes"`
	P95Minutes  []float64   `json:"p95_minutes"`
	RunCounts   []int       `json:"run_counts"`
	// Overall stats for the queried time range
	OverallMeanMinutes float64 `json:"overall_mean_minutes"`
	OverallP50Minutes  float64 `json:"overall_p50_minutes"`
	OverallP90Minutes  float64 `json:"overall_p90_minutes"`
	OverallP95Minutes  float64 `json:"overall_p95_minutes"`
	TotalRuns          int     `json:"total_runs"`
}

// maxTimeSeriesBuckets bounds the zero-filled buckets a time-series response may allocate.
// It retains every dashboard preset, including 180 days of hourly buckets.
const maxTimeSeriesBuckets = 5000

// generateTimeBuckets returns a sorted slice of truncated UTC timestamps from start to end at the given interval.
func generateTimeBuckets(start, end time.Time, interval string) []time.Time {
	start = truncateTime(start.UTC(), interval)
	end = end.UTC()

	var buckets []time.Time
	for t := start; !t.After(end); t = advanceTime(t, interval, 1) {
		buckets = append(buckets, t)
	}
	return buckets
}

// truncateTime truncates a time to the start of the given interval in UTC (like SQL date_trunc).
func truncateTime(t time.Time, interval string) time.Time {
	t = t.UTC()
	switch interval {
	case "hour":
		return t.Truncate(time.Hour)
	case "day":
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	case "week":
		// Truncate to Monday (ISO week start), matching PostgreSQL date_trunc behavior
		weekday := int(t.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return d.AddDate(0, 0, -(weekday - 1))
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	default:
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
}

// advanceTime advances a time by n interval steps.
func advanceTime(t time.Time, interval string, n int) time.Time {
	switch interval {
	case "hour":
		return t.Add(time.Duration(n) * time.Hour)
	case "day":
		return t.AddDate(0, 0, n)
	case "week":
		return t.AddDate(0, 0, 7*n)
	case "month":
		return t.AddDate(0, n, 0)
	default:
		return t.AddDate(0, 0, n)
	}
}

// periodToTimeRange converts a period shorthand (e.g. "7d", "30d", "90d", "180d") to a start/end time range in UTC.
func periodToTimeRange(period string) (start, end time.Time) {
	now := time.Now().UTC()
	end = now.Add(24 * time.Hour)
	switch period {
	case "7d":
		start = now.AddDate(0, 0, -7)
	case "90d":
		start = now.AddDate(0, 0, -90)
	case "180d":
		start = now.AddDate(0, 0, -180)
	default:
		start = now.AddDate(0, 0, -30)
	}
	return start, end
}

// periodToInterval returns the interval to use for a given period shorthand.
// Always returns "day" so that charts have consistent daily granularity.
func periodToInterval(_ string) string {
	return "day"
}

// parseTimeRangeParams extracts time range and interval from query parameters.
// Supports a "period" shorthand (1d, 7d, 30d, 90d) or explicit start/end (RFC3339).
// The interval is automatically derived from the period unless explicitly overridden.
// defaultRange reports whether both bounds fell back to their defaults.
func parseTimeRangeParams(r *http.Request) (start, end time.Time, interval string, defaultRange bool, err error) {
	query := r.URL.Query()
	explicitInterval := query.Get("interval")

	// Check for period shorthand first
	if period := query.Get("period"); period != "" {
		start, end = periodToTimeRange(period)
		interval = periodToInterval(period)
		// Allow explicit override
		switch explicitInterval {
		case "hour", "day", "week", "month":
			interval = explicitInterval
		}
		return start, end, interval, false, nil
	}

	// Fall back to explicit start/end
	interval = "day"
	switch explicitInterval {
	case "hour", "day", "week", "month":
		interval = explicitInterval
	}

	// Only omitted and zero timestamps should select the default range.
	parseBound := func(name string) (time.Time, error) {
		value := query.Get(name)
		if value == "" {
			return time.Time{}, nil
		}
		t, parseErr := time.Parse(time.RFC3339, value)
		if parseErr != nil {
			return time.Time{}, fmt.Errorf("invalid %s: must be RFC3339", name)
		}
		return t, nil
	}
	start, err = parseBound("start")
	if err != nil {
		return time.Time{}, time.Time{}, "", false, err
	}
	end, err = parseBound("end")
	if err != nil {
		return time.Time{}, time.Time{}, "", false, err
	}
	defaultRange = start.IsZero() && end.IsZero()
	if start.IsZero() {
		start = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if end.IsZero() {
		end = time.Now().Add(24 * time.Hour)
	}

	return start, end, interval, defaultRange, nil
}

func parseTimeSeriesParams(r *http.Request) (start, end time.Time, interval string, err error) {
	start, end, interval, defaultRange, err := parseTimeRangeParams(r)
	if err != nil {
		return time.Time{}, time.Time{}, "", err
	}
	// The 2020 default exceeds the hourly cap. Never shorten an explicit range.
	if interval == "hour" && defaultRange {
		start, end = periodToTimeRange("180d")
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, "", fmt.Errorf("end must not be before start")
	}
	// Both endpoints count, so the first excluded bucket starts exactly n steps after alignment.
	limit := advanceTime(truncateTime(start, interval), interval, maxTimeSeriesBuckets)
	if !end.Before(limit) {
		return time.Time{}, time.Time{}, "", fmt.Errorf("time range exceeds %d %s buckets", maxTimeSeriesBuckets, interval)
	}
	return start, end, interval, nil
}

// getDurationStatsHandler returns agent run duration statistics as JSON for chart rendering.
// Supports query params: start (RFC3339), end (RFC3339), interval (hour|day|week|month).
func (mod *Module) getDurationStatsHandler(w http.ResponseWriter, r *http.Request) {
	if mod.indexStore == nil {
		http.Error(w, "Agent index store is not configured", http.StatusServiceUnavailable)
		return
	}

	start, end, interval, err := parseTimeSeriesParams(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	stats, err := mod.indexStore.GetDurationStats(r.Context(), start, end, interval)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get duration stats: %v", err), http.StatusInternalServerError)
		return
	}

	overallStats, err := mod.indexStore.GetOverallDurationStats(r.Context(), start, end)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get overall duration stats: %v", err), http.StatusInternalServerError)
		return
	}

	// If no DB rows, return empty arrays (no data to display)
	if len(stats) == 0 {
		response := DurationStatsResponse{
			Timestamps:  make([]time.Time, 0),
			MeanMinutes: make([]float64, 0),
			P50Minutes:  make([]float64, 0),
			P90Minutes:  make([]float64, 0),
			P95Minutes:  make([]float64, 0),
			RunCounts:   make([]int, 0),
		}
		// Still include overall stats even if this time range has no data
		if overallStats != nil {
			response.OverallMeanMinutes = overallStats.MeanMinutes
			response.OverallP50Minutes = overallStats.P50Minutes
			response.OverallP90Minutes = overallStats.P90Minutes
			response.OverallP95Minutes = overallStats.P95Minutes
			response.TotalRuns = overallStats.TotalRuns
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
		return
	}

	// Index DB rows by bucket (normalized to UTC) for O(1) lookup during zero-fill
	statsByBucket := make(map[time.Time]DurationStatsRow, len(stats))
	for _, stat := range stats {
		statsByBucket[stat.Bucket.UTC()] = stat
	}

	// Generate complete time series with zero-filled gaps
	buckets := generateTimeBuckets(start, end, interval)

	response := DurationStatsResponse{
		Timestamps:  make([]time.Time, len(buckets)),
		MeanMinutes: make([]float64, len(buckets)),
		P50Minutes:  make([]float64, len(buckets)),
		P90Minutes:  make([]float64, len(buckets)),
		P95Minutes:  make([]float64, len(buckets)),
		RunCounts:   make([]int, len(buckets)),
	}

	for i, bucket := range buckets {
		response.Timestamps[i] = bucket
		if stat, ok := statsByBucket[bucket]; ok {
			response.MeanMinutes[i] = stat.MeanMinutes
			response.P50Minutes[i] = stat.P50Minutes
			response.P90Minutes[i] = stat.P90Minutes
			response.P95Minutes[i] = stat.P95Minutes
			response.RunCounts[i] = stat.RunCount
		}
		// else: zero values (default)
	}

	// Add overall stats
	if overallStats != nil {
		response.OverallMeanMinutes = overallStats.MeanMinutes
		response.OverallP50Minutes = overallStats.P50Minutes
		response.OverallP90Minutes = overallStats.P90Minutes
		response.OverallP95Minutes = overallStats.P95Minutes
		response.TotalRuns = overallStats.TotalRuns
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, fmt.Sprintf("failed to encode response: %v", err), http.StatusInternalServerError)
		return
	}
}

// ChoiceStatsResponse represents the JSON response for the choice stats API
type ChoiceStatsResponse struct {
	Labels       []string  `json:"labels"`
	Values       []int     `json:"values"`
	Descriptions []*string `json:"descriptions"`
}

// getChoiceStatsHandler returns agent choice distribution as JSON for pie chart rendering.
// Supports query params: period (1d|7d|30d|90d) or start/end (RFC3339).
func (mod *Module) getChoiceStatsHandler(w http.ResponseWriter, r *http.Request) {
	if mod.indexStore == nil {
		http.Error(w, "Agent index store is not configured", http.StatusServiceUnavailable)
		return
	}

	start, end, _, _, err := parseTimeRangeParams(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	stats, err := mod.indexStore.GetChoiceStats(r.Context(), start, end)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get choice stats: %v", err), http.StatusInternalServerError)
		return
	}

	// Transform into chart-friendly format
	response := ChoiceStatsResponse{
		Labels:       make([]string, len(stats)),
		Values:       make([]int, len(stats)),
		Descriptions: make([]*string, len(stats)),
	}

	for i, stat := range stats {
		response.Labels[i] = stat.Choice
		response.Values[i] = stat.TotalCount
		response.Descriptions[i] = stat.Description
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, fmt.Sprintf("failed to encode response: %v", err), http.StatusInternalServerError)
		return
	}
}

// ChoiceOverTimeStatsResponse is the JSON response for choice distribution over time
type ChoiceOverTimeStatsResponse struct {
	Datasets []ChoiceOverTimeDataset `json:"datasets"`
}

// ChoiceOverTimeDataset represents a single choice's data over time
type ChoiceOverTimeDataset struct {
	Label string                    `json:"label"`
	Data  []ChoiceOverTimeDataPoint `json:"data"`
}

// ChoiceOverTimeDataPoint represents a single data point
type ChoiceOverTimeDataPoint struct {
	X time.Time `json:"x"`
	Y int       `json:"y"`
}

// getChoiceOverTimeStatsHandler returns agent choice distribution over time as JSON for stacked bar chart.
// Supports query params: start (RFC3339), end (RFC3339), interval (hour|day|week|month).
func (mod *Module) getChoiceOverTimeStatsHandler(w http.ResponseWriter, r *http.Request) {
	if mod.indexStore == nil {
		http.Error(w, "Agent index store is not configured", http.StatusServiceUnavailable)
		return
	}

	start, end, interval, err := parseTimeSeriesParams(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	stats, err := mod.indexStore.GetChoiceOverTimeStats(r.Context(), start, end, interval)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get choice over time stats: %v", err), http.StatusInternalServerError)
		return
	}

	// If no DB rows, return empty datasets
	if len(stats) == 0 {
		response := ChoiceOverTimeStatsResponse{
			Datasets: []ChoiceOverTimeDataset{},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
		return
	}

	// Generate complete time series buckets
	buckets := generateTimeBuckets(start, end, interval)

	// Group DB rows by (choice, bucket) for O(1) lookup (normalize to UTC)
	type choiceBucketKey struct {
		choice string
		bucket time.Time
	}
	countByKey := make(map[choiceBucketKey]int, len(stats))
	choiceSet := make(map[string]struct{})
	for _, stat := range stats {
		countByKey[choiceBucketKey{stat.FinalChoice, stat.Bucket.UTC()}] = stat.Count
		choiceSet[stat.FinalChoice] = struct{}{}
	}

	// Build sorted list of choices
	choices := make([]string, 0, len(choiceSet))
	for choice := range choiceSet {
		choices = append(choices, choice)
	}
	sort.Slice(choices, func(i, j int) bool {
		return strings.ToLower(choices[i]) < strings.ToLower(choices[j])
	})

	// Build zero-filled datasets for each choice
	datasets := make([]ChoiceOverTimeDataset, 0, len(choices))
	for _, choice := range choices {
		data := make([]ChoiceOverTimeDataPoint, len(buckets))
		for i, bucket := range buckets {
			count := countByKey[choiceBucketKey{choice, bucket}]
			data[i] = ChoiceOverTimeDataPoint{X: bucket, Y: count}
		}
		datasets = append(datasets, ChoiceOverTimeDataset{
			Label: choice,
			Data:  data,
		})
	}

	response := ChoiceOverTimeStatsResponse{
		Datasets: datasets,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, fmt.Sprintf("failed to encode response: %v", err), http.StatusInternalServerError)
		return
	}
}
