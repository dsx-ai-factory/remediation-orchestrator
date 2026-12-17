// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

const (
	validationMetricsMaxBytes             = 128 * 1024
	validationMetricsDefaultScatterPoints = 500
	validationMetricsMaxScatterPoints     = 5000
)

const (
	metricSectionStats         = "stats"
	metricSectionTrendBuckets  = "trend_buckets"
	metricSectionHistBuckets   = "hist_buckets"
	metricSectionBoxBuckets    = "box_buckets"
	metricSectionScatterPoints = "scatter_points"
)

var (
	validationMetricSections = []string{
		metricSectionStats, metricSectionTrendBuckets, metricSectionHistBuckets, metricSectionBoxBuckets, metricSectionScatterPoints,
	}
	validationMetricDefaultSections = []string{metricSectionStats, metricSectionTrendBuckets}
)

var validationMetricsCatalogTool = &mcp.Tool{
	Name: "validation_metrics_catalog",
	Description: fmt.Sprintf("Get the test names that have numeric metrics, with the metric names of each test. "+
		"Use these names as test_name and metric_name to get the values of one metric. The names are case-sensitive. "+
		"The catalog has only the results that Remediation Orchestrator recorded in the last lookback_days days. "+
		"This period starts when a result was recorded, not when the test ran. "+
		"The catalog changes slowly. Get it one time for a task, not before each query. "+
		"The JSON text of the result is at most %d KB. If the catalog is larger, the tool returns an error. "+
		"Then set names_only to get the test names. Then set test_name to get the metric names of one test.", validationMetricsMaxBytes/1024),
}

var validationMetricsDataTool = &mcp.Tool{
	Name: "validation_metrics_data",
	Description: fmt.Sprintf("Get the values of one metric of one test in a time window. Get the test names and the metric names from the metrics catalog. "+
		"The window is the statistical baseline for the outliers, the box whiskers and the histogram bins. "+
		"Trend buckets and box buckets are daily when the window is %[2]d days or less. When the window is longer, they are weekly. "+
		"If no value matches, or if the test name or the metric name is unknown, stats.count is 0 and the sections are empty. "+
		"To examine outliers, use box_buckets. Most values are for one host. A test-level value has hostname null. "+
		"The JSON text of the result is at most %[1]d KB. The tool keeps the oldest scatter points. "+
		"It removes the newer points when there are more than max_scatter_points, or when the result would be larger than %[1]d KB. "+
		"Then scatter_points_truncated is true, and scatter_points_total gives the number of points in the window. "+
		"If the result without scatter points is larger than %[1]d KB, the tool returns an error. Then use a shorter window or fewer sections.",
		validationMetricsMaxBytes/1024, int(results.DailyBucketMaxWindow/(24*time.Hour))),
}

// ValidationMetricsCatalogParams is the MCP request for the validation_metrics_catalog tool.
type ValidationMetricsCatalogParams struct {
	NamesOnly bool   `json:"names_only,omitempty" jsonschema:"If true, return only the test names, in test_names. Do not set test_name with this parameter."`
	TestName  string `json:"test_name,omitempty" jsonschema:"Return only the metric names of this test. The name is case-sensitive. If the catalog does not have the test, test_metrics is empty. Do not set names_only with this parameter."`
}

// ValidationMetricsCatalogNamesResult is the result of
// validation_metrics_catalog when names_only is true.
type ValidationMetricsCatalogNamesResult struct {
	TestNames    []string `json:"test_names"`
	LookbackDays int      `json:"lookback_days"`
}

// ValidationMetricsDataParams is the MCP request for the validation_metrics_data tool.
type ValidationMetricsDataParams struct {
	TestName         string   `json:"test_name" jsonschema:"Test name from the metrics catalog. The name is case-sensitive. Required."`
	MetricName       string   `json:"metric_name" jsonschema:"Metric name of the test, from the metrics catalog. The name is case-sensitive. Required."`
	From             string   `json:"from" jsonschema:"Start of the window: the earliest test_timestamp, in RFC 3339 format with a time zone, for example 2026-08-18T00:00:00Z. Required."`
	To               string   `json:"to" jsonschema:"End of the window: the latest test_timestamp, in RFC 3339 format with a time zone, for example 2026-08-18T23:59:59Z. It must be after from. Required."`
	NodeFilter       string   `json:"node_filter,omitempty" jsonschema:"Hosts to include. Use a Slurm node list with brackets, for example node[001-004], for at most 10000 hosts. Or use a regular expression without brackets, of at most 200 characters."`
	Tags             []string `json:"tags,omitempty" jsonschema:"Tags. A value matches when its run has one or more of these tags."`
	HWConfig         string   `json:"hw_config,omitempty" jsonschema:"Hardware configuration. A value matches only when its run has the tag hw_config:<value>. If you also set sw_config, the run must have the two tags."`
	SWConfig         string   `json:"sw_config,omitempty" jsonschema:"Software configuration. A value matches only when its run has the tag sw_config:<value>. If you also set hw_config, the run must have the two tags."`
	Include          []string `json:"include,omitempty" jsonschema:"Sections to return: stats, trend_buckets, hist_buckets, box_buckets or scatter_points. Default: stats and trend_buckets. The tool always returns unit."`
	MaxScatterPoints *int     `json:"max_scatter_points,omitempty" jsonschema:"Maximum number of scatter points, from 1 to 5000. Default 500. Send it only when include has scatter_points."`
}

// ValidationMetricsDataResult has only the sections in include. An included
// section without data is []. scatter_points_total counts all points in the
// window, and scatter_points_truncated is true when the tool removed points.
type ValidationMetricsDataResult struct {
	Unit                   string                 `json:"unit"`
	Stats                  *results.MetricStats   `json:"stats,omitempty"`
	TrendBuckets           []results.TrendBucket  `json:"trend_buckets,omitzero"`
	HistBuckets            []results.HistBucket   `json:"hist_buckets,omitzero"`
	BoxBuckets             []results.BoxBucket    `json:"box_buckets,omitzero"`
	ScatterPointsTotal     *int                   `json:"scatter_points_total,omitempty"`
	ScatterPointsTruncated *bool                  `json:"scatter_points_truncated,omitempty"`
	ScatterPoints          []results.ScatterPoint `json:"scatter_points,omitzero"`
}

// handleValidationMetricsCatalog returns the MCP tool handler for
// validation_metrics_catalog. It reads the same data as
// GET /api/v1/screen-test/metrics/catalog, and returns all of the catalog,
// only the test names, or only one test.
func handleValidationMetricsCatalog(reader validationReader) func(context.Context, *mcp.CallToolRequest, *ValidationMetricsCatalogParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *ValidationMetricsCatalogParams) (*mcp.CallToolResult, any, error) {
		if params.NamesOnly && params.TestName != "" {
			return nil, nil, errors.New("names_only and test_name are set. Set only one of them")
		}
		catalog, err := reader.MetricsCatalog(ctx)
		if err != nil {
			return nil, nil, err
		}
		text, err := json.Marshal(metricsCatalogResult(catalog, params))
		if err != nil {
			return nil, nil, err
		}
		if len(text) > validationMetricsMaxBytes {
			sizeErr := fmt.Errorf("the catalog is %d KB. The limit is %d KB", kilobytes(len(text)), validationMetricsMaxBytes/1024)
			if params.NamesOnly || params.TestName != "" {
				return nil, nil, sizeErr
			}
			return nil, nil, fmt.Errorf("%w. Set names_only to get the test names. Then set test_name to get the metric names of one test", sizeErr)
		}
		return textToolResult(text), nil, nil
	}
}

func metricsCatalogResult(catalog screentest.TestMetricCatalog, params *ValidationMetricsCatalogParams) any {
	switch {
	case params.NamesOnly:
		return ValidationMetricsCatalogNamesResult{
			TestNames:    nonNil(slices.Sorted(maps.Keys(catalog.TestMetrics))),
			LookbackDays: catalog.LookbackDays,
		}
	case params.TestName != "":
		testMetrics := map[string][]string{}
		if metrics, ok := catalog.TestMetrics[params.TestName]; ok {
			testMetrics[params.TestName] = metrics
		}
		return screentest.TestMetricCatalog{TestMetrics: testMetrics, LookbackDays: catalog.LookbackDays}
	default:
		return catalog
	}
}

// handleValidationMetricsData returns the MCP tool handler for
// validation_metrics_data. It reads the same data as
// GET /api/v1/screen-test/metrics/data, and returns only the sections in
// include, in at most validationMetricsMaxBytes.
func handleValidationMetricsData(reader validationReader) func(context.Context, *mcp.CallToolRequest, *ValidationMetricsDataParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *ValidationMetricsDataParams) (*mcp.CallToolResult, any, error) {
		sections, maxPoints, err := metricsDataOptions(params)
		if err != nil {
			return nil, nil, err
		}
		query, err := metricsDataQuery(params)
		if err != nil {
			return nil, nil, err
		}
		data, err := reader.MetricsData(ctx, query)
		if err != nil {
			return nil, nil, err
		}
		return metricsDataResult(data, sections, maxPoints)
	}
}

func metricsDataOptions(params *ValidationMetricsDataParams) ([]string, int, error) {
	sections := params.Include
	if len(sections) == 0 {
		sections = validationMetricDefaultSections
	}
	for _, section := range sections {
		if !slices.Contains(validationMetricSections, section) {
			return nil, 0, fmt.Errorf("include item %q is not known. Use %s", section, strings.Join(validationMetricSections, ", "))
		}
	}
	if params.MaxScatterPoints == nil {
		return sections, validationMetricsDefaultScatterPoints, nil
	}
	if !slices.Contains(sections, metricSectionScatterPoints) {
		return nil, 0, fmt.Errorf("max_scatter_points is set, but include does not have %s", metricSectionScatterPoints)
	}
	maxPoints := *params.MaxScatterPoints
	if maxPoints < 1 || maxPoints > validationMetricsMaxScatterPoints {
		return nil, 0, fmt.Errorf("max_scatter_points must be from 1 to %d, got %d", validationMetricsMaxScatterPoints, maxPoints)
	}
	return sections, maxPoints, nil
}

func metricsDataQuery(params *ValidationMetricsDataParams) (url.Values, error) {
	query := url.Values{}
	if err := setListParams(query, listParam{"tags", params.Tags}); err != nil {
		return nil, err
	}
	setStringParam(query, "test_name", params.TestName)
	setStringParam(query, "metric_name", params.MetricName)
	setStringParam(query, "from", params.From)
	setStringParam(query, "to", params.To)
	setStringParam(query, "node_filter", params.NodeFilter)
	setStringParam(query, "hw_config", params.HWConfig)
	setStringParam(query, "sw_config", params.SWConfig)
	return query, nil
}

func metricsDataResult(data *results.MetricTrendResult, sections []string, maxPoints int) (*mcp.CallToolResult, any, error) {
	out := metricSectionsResult(data, sections)
	base, err := json.Marshal(out)
	if err != nil {
		return nil, nil, err
	}
	if len(base) > validationMetricsMaxBytes {
		return nil, nil, fmt.Errorf("the result without scatter points is %d KB. The limit is %d KB. Use a shorter window or fewer sections in include",
			kilobytes(len(base)), validationMetricsMaxBytes/1024)
	}
	if !slices.Contains(sections, metricSectionScatterPoints) {
		return textToolResult(base), nil, nil
	}

	kept, err := scatterPointsWithinLimit(data.ScatterPoints, maxPoints, len(base))
	if err != nil {
		return nil, nil, err
	}
	out.ScatterPoints = nonNil(kept)
	*out.ScatterPointsTruncated = len(kept) < len(data.ScatterPoints)
	return jsonToolResult(out)
}

func metricSectionsResult(data *results.MetricTrendResult, sections []string) ValidationMetricsDataResult {
	out := ValidationMetricsDataResult{Unit: data.Unit}
	for _, section := range sections {
		switch section {
		case metricSectionStats:
			stats := data.Stats
			out.Stats = &stats
		case metricSectionTrendBuckets:
			out.TrendBuckets = nonNil(data.TrendBuckets)
		case metricSectionHistBuckets:
			out.HistBuckets = nonNil(data.HistBuckets)
		case metricSectionBoxBuckets:
			out.BoxBuckets = nonNil(data.BoxBuckets)
		case metricSectionScatterPoints:
			total, truncated := len(data.ScatterPoints), false
			out.ScatterPointsTotal = &total
			out.ScatterPointsTruncated = &truncated
			out.ScatterPoints = []results.ScatterPoint{}
		}
	}
	return out
}

// baseSize has scatter_points_truncated false. true is one byte shorter, so
// the sum is an upper bound of the final text.
func scatterPointsWithinLimit(points []results.ScatterPoint, maxPoints, baseSize int) ([]results.ScatterPoint, error) {
	size, kept := baseSize, 0
	for _, point := range points[:min(len(points), maxPoints)] {
		encoded, err := json.Marshal(point)
		if err != nil {
			return nil, err
		}
		add := len(encoded)
		if kept > 0 {
			add++
		}
		if size+add > validationMetricsMaxBytes {
			break
		}
		size += add
		kept++
	}
	return points[:kept], nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func kilobytes(n int) int {
	return (n + 1023) / 1024
}
