// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/log"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptworkflow"
)

func TestMetricsModule(t *testing.T) {
	t.Parallel()
	// Create a test environment with shared Temporal
	env := NewTestEnvironment(t,
		WithMockDB(),
		WithModuleConfig("testing", ``),
		WithModuleConfig("metrics", ``),
		WithScript("metrics_test.star", `
def test_record_gauge():
	count = metrics.set_int_gauge('test_gauge', 7, attrs={"testkey1": "testval", "testkey2": "testval2"})
	testing.assert(count, 7)

def test_increment_counter():
	count = metrics.increment_int_counter('test_counter', 2, attrs={"testkey1": "testval", "testkey2": "testval2"})
	testing.assert(count, 2)

register_workflow(test_record_gauge)
metrics.define_int_gauge('test_gauge', 'gauge_for_testing')

register_workflow(test_increment_counter)
metrics.define_int_counter('test_counter', 'counter_for_testing')
`),
	)

	for _, wf := range []string{"test_record_gauge", "test_increment_counter"} {
		t.Run(wf, func(t *testing.T) {
			workflowRun := env.RunWorkflow("metrics_test.star", wf, nil)
			err := workflowRun.Get(t.Context(), nil)
			if err != nil {
				t.Fatalf("Failed to get workflow result: %v", err)
			}
		})
	}

	// TODO: how the heck do you expose a prometheus scrape compatible endpoint
	// so we can easily test this actually works
	// or an in-process OTEL thingy?
	rec := httptest.NewRecorder()
	env.MaestroMux.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("Expected status code %d, got %d", http.StatusOK, rec.Code)
	}
}

// JSON can't store infinity, so if the analysis held a metric's boundaries, this run
// would get no timeline.
func TestMetricRecordingIsAnalyzed(t *testing.T) {
	t.Parallel()
	const script = "metric_analysis_test.star"
	env := NewTestEnvironment(t,
		WithMockDB(),
		WithModuleConfig("metrics", ``),
		WithScript(script, `
GAUGE = metrics.define_int_gauge("a_gauge", "A gauge.")
COUNTER = metrics.define_int_counter("a_counter", "A counter.")
HISTOGRAM = metrics.define_float_histogram("a_histogram", "A histogram.", [1.0, float("inf")])

def record():
	metrics.set_int_gauge(GAUGE, 7)
	metrics.increment_int_counter(COUNTER, 2)
	metrics.record_float_histogram(HISTOGRAM, 0.5)

register_workflow(record)
`),
	)
	run := env.RunWorkflow(script, "record", nil)
	if err := run.Get(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	analysis, err := scriptworkflow.ReplayAndAnalyze(t.Context(), env.TemporalService.GetClient(),
		log.NewStructuredLogger(env.logger), env.Runtime, run.GetID(), run.GetRunID())
	if err != nil {
		t.Fatal(err)
	}
	defer analysis.Close()
	events, err := analysis.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, event := range events {
		if call, ok := event.(*scriptworkflow.FunctionCallEvent); ok && strings.HasPrefix(call.Details.FunctionName, "metrics.") {
			got[call.Details.FunctionName] = call.Details.Args[0]
		}
	}
	want := map[string]any{
		"metrics.set_int_gauge":          map[string]any{"Name": "a_gauge"},
		"metrics.increment_int_counter":  map[string]any{"Name": "a_counter"},
		"metrics.record_float_histogram": map[string]any{"Name": "a_histogram"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("recorded metrics in the analysis = %v, want %v", got, want)
	}
}
