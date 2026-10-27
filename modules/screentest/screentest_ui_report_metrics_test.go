// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

func TestRenderTestDetailsTableHTML_MNSTTestNameLink(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	store := results.NewStore(db, nil)

	nodeStatus := results.StatusPassed
	parsed := &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID:         "render-mnst-run",
			TestTimestamp: time.Now(),
			SchemaVersion: "1.0.1",
			TestType:      results.TestTypeMNST,
			ResultPath:    "s3://bucket/render-mnst/results.json",
			OverallPassed: false,
			TotalTests:    1,
			PassedTests:   0,
			FailedTests:   1,
		},
		Results: []*parser.ParsedTest{
			{
				TestName: "gpu_burn_check",
				Status:   results.StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: &nodeStatus}},
				Failures: []parser.ParsedFailure{{TestName: "gpu_burn_check", ErrorMessage: "GPU temp exceeded"}},
			},
		},
	}

	summaryID, err := store.StoreResult(context.Background(), parsed)
	if err != nil {
		t.Fatalf("StoreResult failed: %v", err)
	}

	m := &Module{
		logger:       slogt.New(t),
		resultsStore: store,
	}

	workflowID := "wf-seed-mnst-render-test"
	html, err := m.renderTestDetailsTableHTML(context.Background(), &reportTestDetailsTableParams{
		SummaryID:  summaryID,
		WorkflowID: workflowID,
		TestType:   results.TestTypeMNST,
	})
	if err != nil {
		t.Fatalf("renderTestDetailsTableHTML returned error: %v", err)
	}
	wantPath := "/screen-test/report/" + workflowID + "/" + results.TestTypeMNST + "/gpu_burn_check"
	htmlStr := string(html)
	if !strings.Contains(htmlStr, wantPath) {
		t.Errorf("rendered HTML should contain MNST report path %q", wantPath)
	}
}

func TestMetricsDetailsProviderGetData_perTestFlatRows(t *testing.T) {
	ctx := t.Context()
	wf, typ, name := "wf-metrics-ui", "SNST", "flat-metrics-test"
	report := &results.ScreenTestResultReport{
		Hostname:   "node-1",
		HostStatus: results.StatusPassed,
		Metrics: []*results.ScreentestMetric{
			{ParsedMetric: parser.ParsedMetric{MetricName: "alpha", ValueText: "1", ValueType: "number"}},
			{ParsedMetric: parser.ParsedMetric{MetricName: "beta", ValueText: "2", ValueType: "number"}},
		},
	}
	p := &metricsDetailsProvider{
		workflowID: wf,
		testType:   typ,
		testName:   name,
		mode:       perTest,
		fetched:    &results.GetScreenTestReportsResult{Reports: []*results.ScreenTestResultReport{report}},
	}
	data, err := p.GetData(ctx, htmlutil.TableRequest{Page: 1, PageSize: 25})
	if err != nil {
		t.Fatalf("GetData: %v", err)
	}
	if data.TotalItems != 2 {
		t.Fatalf("TotalItems = %d, want 2", data.TotalItems)
	}
	if len(data.Rows) != 2 {
		t.Fatalf("len(Rows) = %d, want 2", len(data.Rows))
	}
	first := data.Rows[0].(map[string]any)
	if got, want := first[results.ColMetricName], "alpha"; got != want {
		t.Fatalf("first row metric name = %v, want %q", got, want)
	}
}

func TestMetricsDetailsProviderGetData_perHostRowsAndSubrows(t *testing.T) {
	ctx := t.Context()
	wf, typ, name := "wf-metrics-ui", "SNST", "host-metrics-test"
	h := "gpu-1"
	report := &results.ScreenTestResultReport{
		Hostname:   "node-1",
		HostStatus: results.StatusPassed,
		Metrics: []*results.ScreentestMetric{
			{ParsedMetric: parser.ParsedMetric{
				Hostname:   &h,
				MetricName: "m1",
				ValueText:  "v1",
				ValueType:  "string",
			}},
		},
	}
	p := &metricsDetailsProvider{
		workflowID: wf,
		testType:   typ,
		testName:   name,
		mode:       perHost,
		fetched:    &results.GetScreenTestReportsResult{Reports: []*results.ScreenTestResultReport{report}},
	}
	data, err := p.GetData(ctx, htmlutil.TableRequest{Page: 1, PageSize: 25})
	if err != nil {
		t.Fatalf("GetData: %v", err)
	}
	if data.TotalItems != 1 {
		t.Fatalf("TotalItems = %d, want 1", data.TotalItems)
	}
	row := data.Rows[0].(map[string]any)
	if got, want := row[results.ColHostname], h; got != want {
		t.Fatalf("ColHostname = %v, want %q", got, want)
	}
	sub, ok := row["_subRow"].([]map[string]any)
	if !ok || len(sub) != 1 {
		t.Fatalf("_subRow = %#v, want one detail row", row["_subRow"])
	}
	if got, want := sub[0][results.ColMetricName], "m1"; got != want {
		t.Fatalf("subrow metric name = %v, want %q", got, want)
	}
}

func TestMetricHostnameMeansPerHost(t *testing.T) {
	h := "gpu-1"
	pairwise := "nvl-a → nvl-b"
	star := "*"
	spaced := "  *  "
	empty := ""
	tests := []struct {
		host *string
		want bool
	}{
		{nil, false},
		{&empty, false},
		{&star, false},
		{&spaced, false},
		{&h, true},
		{&pairwise, true},
	}
	for _, tt := range tests {
		if got := metricHostnameMeansPerHost(tt.host); got != tt.want {
			t.Errorf("metricHostnameMeansPerHost(%v) = %v, want %v", tt.host, got, tt.want)
		}
	}
}

func TestSafeMetricsTableID_noDotsInSelector(t *testing.T) {
	// Dots in workflow IDs break document.querySelector("#table-content-metrics-table-…")
	// because "." starts a class selector in CSS
	id := SafeMetricsTableID("wf.screen_test.star-123", "mnst", "iperf_pair")
	if strings.Contains(id, ".") {
		t.Fatalf("SafeMetricsTableID must not contain dots: got %q", id)
	}
	want := "metrics-table-wf-screen_test-star-123-mnst-iperf_pair"
	if id != want {
		t.Fatalf("SafeMetricsTableID = %q, want %q", id, want)
	}
}
