// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

func scatterPoints(n int, hostnameLen int) []results.ScatterPoint {
	base := time.Date(2026, 8, 18, 0, 0, 0, 0, time.UTC)
	points := make([]results.ScatterPoint, n)
	for i := range points {
		run := fmt.Sprintf("run%d", i)
		points[i] = results.ScatterPoint{RunID: &run, Timestamp: base.Add(time.Duration(i) * time.Minute), Value: float64(i), IsOutlier: i%3 == 1}
		if i%5 == 4 {
			continue
		}
		host := fmt.Sprintf("node%04d", i)
		host += strings.Repeat("x", max(0, hostnameLen-len(host)))
		points[i].Hostname = &host
	}
	return points
}

func callMetricsData(t *testing.T, metrics results.MetricTrendResult, params ValidationMetricsDataParams) (string, error) {
	t.Helper()
	// The handler gets copies, so a change to its input does not also change the expected values.
	metrics.ScatterPoints = slices.Clone(metrics.ScatterPoints)
	metrics.TrendBuckets = slices.Clone(metrics.TrendBuckets)
	metrics.HistBuckets = slices.Clone(metrics.HistBuckets)
	metrics.BoxBuckets = slices.Clone(metrics.BoxBuckets)
	reader := &mockValidationReader{metrics: metrics}
	res, _, err := handleValidationMetricsData(reader)(context.Background(), nil, &params)
	if err != nil {
		return "", err
	}
	return toolResultText(t, res), nil
}

func decodeMetricsData(t *testing.T, text string) (map[string]json.RawMessage, ValidationMetricsDataResult) {
	t.Helper()
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &keys); err != nil {
		t.Fatalf("decode keys: %v", err)
	}
	var out ValidationMetricsDataResult
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return keys, out
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestValidationMetricsData_Sections(t *testing.T) {
	full := results.MetricTrendResult{
		Unit:          "GB/s",
		Stats:         results.MetricStats{Count: 2},
		ScatterPoints: scatterPoints(5, 0),
		TrendBuckets:  []results.TrendBucket{{Median: 1}},
		HistBuckets:   []results.HistBucket{{Count: 2}},
		BoxBuckets:    []results.BoxBucket{{Median: 1}},
	}
	all := []string{"stats", "trend_buckets", "hist_buckets", "box_buckets", "scatter_points"}
	allKeys := []string{"box_buckets", "hist_buckets", "scatter_points", "scatter_points_total", "scatter_points_truncated", "stats", "trend_buckets", "unit"}

	tests := []struct {
		name     string
		metrics  results.MetricTrendResult
		include  []string
		wantKeys []string
		wantText string
	}{
		{
			name:     "default sections",
			metrics:  full,
			wantKeys: []string{"stats", "trend_buckets", "unit"},
			wantText: `"unit":"GB/s"`,
		},
		{
			name:     "all sections",
			metrics:  full,
			include:  all,
			wantKeys: allKeys,
		},
		{
			name:     "only box buckets",
			metrics:  full,
			include:  []string{"box_buckets"},
			wantKeys: []string{"box_buckets", "unit"},
		},
		{
			name:     "empty result gives empty sections",
			include:  all,
			wantKeys: allKeys,
			wantText: `"trend_buckets":[],"hist_buckets":[],"box_buckets":[],"scatter_points_total":0,"scatter_points_truncated":false,"scatter_points":[]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, err := callMetricsData(t, tt.metrics, ValidationMetricsDataParams{Include: tt.include})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			keys, out := decodeMetricsData(t, text)
			if got := sortedKeys(keys); !slices.Equal(got, tt.wantKeys) {
				t.Errorf("keys = %v, want %v", got, tt.wantKeys)
			}
			if _, ok := keys["stats"]; ok && !reflect.DeepEqual(*out.Stats, tt.metrics.Stats) {
				t.Errorf("stats = %+v, want %+v", *out.Stats, tt.metrics.Stats)
			}
			if _, ok := keys["trend_buckets"]; ok && !reflect.DeepEqual(out.TrendBuckets, nonNil(tt.metrics.TrendBuckets)) {
				t.Errorf("trend_buckets = %+v, want %+v", out.TrendBuckets, tt.metrics.TrendBuckets)
			}
			if _, ok := keys["hist_buckets"]; ok && !reflect.DeepEqual(out.HistBuckets, nonNil(tt.metrics.HistBuckets)) {
				t.Errorf("hist_buckets = %+v, want %+v", out.HistBuckets, tt.metrics.HistBuckets)
			}
			if _, ok := keys["box_buckets"]; ok && !reflect.DeepEqual(out.BoxBuckets, nonNil(tt.metrics.BoxBuckets)) {
				t.Errorf("box_buckets = %+v, want %+v", out.BoxBuckets, tt.metrics.BoxBuckets)
			}
			if _, ok := keys["scatter_points"]; ok && !reflect.DeepEqual(out.ScatterPoints, nonNil(tt.metrics.ScatterPoints)) {
				t.Errorf("scatter_points = %+v, want %+v", out.ScatterPoints, tt.metrics.ScatterPoints)
			}
			if !strings.Contains(text, tt.wantText) {
				t.Errorf("result = %s, want it to contain %s", text, tt.wantText)
			}
		})
	}
}

func TestValidationMetricsData_ScatterPoints(t *testing.T) {
	tests := []struct {
		name          string
		points        []results.ScatterPoint
		maxPoints     *int
		wantKept      int
		wantTruncated bool
	}{
		{name: "default limit", points: scatterPoints(validationMetricsDefaultScatterPoints+1, 0), wantKept: validationMetricsDefaultScatterPoints, wantTruncated: true},
		{name: "max_scatter_points", points: scatterPoints(10, 0), maxPoints: intPtr(3), wantKept: 3, wantTruncated: true},
		{name: "all points fit", points: scatterPoints(3, 0), maxPoints: intPtr(3), wantKept: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, err := callMetricsData(t, results.MetricTrendResult{ScatterPoints: tt.points}, ValidationMetricsDataParams{
				Include:          []string{"scatter_points"},
				MaxScatterPoints: tt.maxPoints,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			_, out := decodeMetricsData(t, text)
			if !reflect.DeepEqual(out.ScatterPoints, tt.points[:tt.wantKept]) {
				t.Errorf("got %d points, want the first %d: %+v", len(out.ScatterPoints), tt.wantKept, out.ScatterPoints)
			}
			if *out.ScatterPointsTotal != len(tt.points) || *out.ScatterPointsTruncated != tt.wantTruncated {
				t.Errorf("total = %d, truncated = %v, want %d, %v", *out.ScatterPointsTotal, *out.ScatterPointsTruncated, len(tt.points), tt.wantTruncated)
			}
		})
	}
}

func TestValidationMetricsData_ByteLimit(t *testing.T) {
	points := scatterPoints(validationMetricsMaxScatterPoints, 200)
	text, err := callMetricsData(t, results.MetricTrendResult{ScatterPoints: points}, ValidationMetricsDataParams{
		Include:          []string{"scatter_points"},
		MaxScatterPoints: intPtr(validationMetricsMaxScatterPoints),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(text) > validationMetricsMaxBytes {
		t.Fatalf("result is %d bytes, want at most %d", len(text), validationMetricsMaxBytes)
	}
	_, out := decodeMetricsData(t, text)
	kept := len(out.ScatterPoints)
	if kept == 0 || !*out.ScatterPointsTruncated {
		t.Fatalf("kept %d points, truncated = %v, want some points and truncated", kept, *out.ScatterPointsTruncated)
	}
	if !reflect.DeepEqual(out.ScatterPoints, points[:kept]) {
		t.Errorf("kept points differ from the first %d points", kept)
	}
	next, err := json.Marshal(points[kept])
	if err != nil {
		t.Fatal(err)
	}
	if len(text)+len(next)+1 <= validationMetricsMaxBytes {
		t.Errorf("point %d fits in %d bytes, but the tool removed it", kept, validationMetricsMaxBytes-len(text))
	}
}

func TestValidationMetricsData_OverLimitWithoutScatter(t *testing.T) {
	items := make([]float64, 200)
	for i := range items {
		items[i] = -1.2345678901234567e-06
	}
	boxes := make([]results.BoxBucket, 100)
	for i := range boxes {
		boxes[i] = results.BoxBucket{Items: items}
	}
	_, err := callMetricsData(t, results.MetricTrendResult{BoxBuckets: boxes}, ValidationMetricsDataParams{Include: []string{"box_buckets"}})
	if err == nil || !strings.Contains(err.Error(), "Use a shorter window or fewer sections in include") {
		t.Errorf("error = %v, want the size error", err)
	}
}

func TestValidationMetricsCatalog_OverLimit(t *testing.T) {
	metrics := make(map[string][]string)
	for i := range 2000 {
		metrics[fmt.Sprintf("test_%04d", i)] = []string{strings.Repeat("m", 100)}
	}
	reader := &mockValidationReader{catalog: screentest.TestMetricCatalog{TestMetrics: metrics}}
	_, _, err := handleValidationMetricsCatalog(reader)(context.Background(), nil, &ValidationMetricsCatalogParams{})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("The limit is %d KB", validationMetricsMaxBytes/1024)) {
		t.Errorf("error = %v, want the size error", err)
	}
}
