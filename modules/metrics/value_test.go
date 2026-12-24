// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"github.com/prometheus/client_golang/prometheus"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

const definitionsStar = `
histogram = metrics.define_float_histogram("a_histogram", "A histogram.", [1.0, 5.0])
`

// scriptRun runs main() of a script that load()s definitionsStar.
type scriptRun struct {
	module  *Module
	reader  *sdkmetric.ManualReader
	version workflow.Version
	// defined, when set, runs before the script loads, as Go modules do.
	defined func()
}

func newScriptRun() *scriptRun {
	return &scriptRun{reader: sdkmetric.NewManualReader(), version: 1}
}

func (r *scriptRun) run(t *testing.T, body string) error {
	t.Helper()
	logger := slogt.New(t)
	w := workertest.NewRecordingWorker()
	r.module = NewModule(w, sdkmetric.NewMeterProvider(sdkmetric.WithReader(r.reader)), "dc", logger)
	if r.defined != nil {
		r.defined()
	}
	rt := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("metrics", r.module)))
	source := func(_ context.Context, name string) (*scriptrt.Script, error) {
		return &scriptrt.Script{Name: name, Contents: definitionsStar}, nil
	}
	session, err := rt.LoadScript(&scriptrt.Script{Name: "main.star", Contents: `load("definitions.star", "histogram")
def main():
` + body}, scriptrt.WithScriptSource(source))
	if err != nil {
		t.Fatal(err)
	}
	return runMain(t, session, r.version, w.Activities)
}

func runMain(t *testing.T, session *scriptrt.Session, version workflow.Version, activities map[string]any) error {
	t.Helper()
	main, err := session.GetGlobal("main")
	if err != nil {
		t.Fatal(err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.OnGetVersion("metrics-bypass-activity", workflow.DefaultVersion, workflow.Version(1)).Return(version)
	for name, fn := range activities {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, runErr := session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		return runErr
	})
	return env.GetWorkflowError()
}

// Older runs record through an activity.
func TestScriptRecordsWithoutStoringADefinition(t *testing.T) {
	for name, version := range map[string]workflow.Version{"direct": 1, "through an activity": workflow.DefaultVersion} {
		t.Run(name, func(t *testing.T) {
			r := newScriptRun()
			r.version = version
			if err := r.run(t, `
    metrics.set_int_gauge("a_gauge", 7)
    metrics.increment_int_counter("a_counter", 2, attrs = {"kind": "test"})
    metrics.record_float_histogram(histogram, 3.0)
`); err != nil {
				t.Fatal(err)
			}
			got := collectMetricAttrs(t, r.reader)
			for _, metric := range []string{"a_gauge", "a_counter", "a_histogram"} {
				if _, ok := got[metric]; !ok {
					t.Errorf("%s was not recorded", metric)
				}
			}
			if kind := got["a_counter"]["kind"]; kind != "test" {
				t.Errorf("a_counter has kind %q, want test", kind)
			}
			if len(r.module.definedIntGauges)+len(r.module.definedIntCounters)+len(r.module.definedFloatHistograms) != 0 {
				t.Error("the script stored a definition in the module")
			}
			h, _ := collected(t, r.reader, "a_histogram").Data.(metricdata.Histogram[float64])
			if len(h.DataPoints) != 1 || !slices.Equal(h.DataPoints[0].Bounds, []float64{1, 5}) {
				t.Errorf("histogram = %+v, want one point with boundaries 1 and 5", h.DataPoints)
			}
		})
	}
}

func TestGoDefinitionCountsOverTheScripts(t *testing.T) {
	for name, version := range map[string]workflow.Version{"direct": 1, "through an activity": workflow.DefaultVersion} {
		t.Run(name, func(t *testing.T) {
			r := newScriptRun()
			r.version = version
			r.defined = func() {
				if err := errors.Join(
					r.module.DefineIntGauge("a_gauge", "From Go."),
					r.module.DefineIntCounter("a_counter", "From Go."),
					r.module.DefineFloatHistogram("a_histogram", "From Go.", []float64{100, 200}),
				); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.run(t, `
    metrics.set_int_gauge("a_gauge", 7)
    metrics.increment_int_counter("a_counter", 2)
    metrics.record_float_histogram(histogram, 3.0)
`); err != nil {
				t.Fatal(err)
			}
			for _, metric := range []string{"a_gauge", "a_counter", "a_histogram"} {
				if got := collected(t, r.reader, metric).Description; got != "From Go." {
					t.Errorf("%s has description %q, want Go's", metric, got)
				}
			}
			h, _ := collected(t, r.reader, "a_histogram").Data.(metricdata.Histogram[float64])
			if len(h.DataPoints) != 1 || !slices.Equal(h.DataPoints[0].Bounds, []float64{100, 200}) {
				t.Errorf("histogram = %+v, want one point with Go's boundaries 100 and 200", h.DataPoints)
			}
		})
	}
}

// A name has no boundaries, so only a run that still records through an activity fails.
func TestHistogramNameWithoutGoDefinitionIsNotRecorded(t *testing.T) {
	for name, test := range map[string]struct {
		version workflow.Version
		wantErr bool
	}{
		"direct":              {version: 1},
		"through an activity": {version: workflow.DefaultVersion, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newScriptRun()
			r.version = test.version
			if err := r.run(t, `    metrics.record_float_histogram("a_histogram", 3.0)`); (err != nil) != test.wantErr {
				t.Errorf("error = %v, want an error: %v", err, test.wantErr)
			}
			if got := collected(t, r.reader, "a_histogram").Data; got != nil {
				t.Errorf("recorded %+v without boundaries", got)
			}
		})
	}
}

// The activity is in the history of an older run, so a replay has to schedule it again.
func TestOlderRunStillRecordsAHistogramNameThroughTheActivity(t *testing.T) {
	logger := slogt.New(t)
	m := NewModule(workertest.NewRecordingWorker(), sdkmetric.NewMeterProvider(), "dc", logger)
	rt := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("metrics", m)))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "main.star", Contents: `
metrics.define_float_histogram("a_histogram", "A histogram.", [1.0, 5.0])
def main():
    metrics.record_float_histogram("a_histogram", 3.0)
`})
	if err != nil {
		t.Fatal(err)
	}
	recorded := 0
	if err := runMain(t, session, workflow.DefaultVersion, map[string]any{
		"metrics/record_float_histogram": func(_ context.Context, args RecordFloatHistogramArgs) (*RecordFloatHistogramResult, error) {
			recorded++
			return &RecordFloatHistogramResult{Value: args.Value}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if recorded != 1 {
		t.Errorf("the activity ran %d times, want 1", recorded)
	}
}

// Tenants share a process. OpenTelemetry tells their histograms apart by the description,
// not by the boundaries.
func TestTenantsKeepTheirOwnHistogram(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	for _, definition := range []string{`"One text.", [1.0, 5.0]`, `"Another text.", [100.0, 200.0]`} {
		logger := slogt.New(t)
		m := NewModule(workertest.NewRecordingWorker(), provider, "dc", logger)
		rt := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("metrics", m)))
		session, err := rt.LoadScript(&scriptrt.Script{Name: "main.star", Contents: `
histogram = metrics.define_float_histogram("a_histogram", ` + definition + `)
def main():
    metrics.record_float_histogram(histogram, 3.0)
`})
		if err != nil {
			t.Fatal(err)
		}
		if err := runMain(t, session, 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string][]float64{}
	for _, m := range rm.ScopeMetrics[0].Metrics {
		h, _ := m.Data.(metricdata.Histogram[float64])
		for _, point := range h.DataPoints {
			got[m.Description] = point.Bounds
		}
	}
	want := map[string][]float64{"One text.": {1, 5}, "Another text.": {100, 200}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("histograms = %v, want %v", got, want)
	}
}

func TestRecordingRefusesAnotherKindOfMetric(t *testing.T) {
	for call, want := range map[string]string{
		`metrics.set_int_gauge(histogram, 1)`:             "set_int_gauge",
		`metrics.increment_int_counter(histogram, 1)`:     "increment_int_counter",
		`metrics.record_float_histogram(["a_name"], 1.0)`: "expected a histogram",
	} {
		if err := newScriptRun().run(t, "    "+call); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", call, err, want)
		}
	}
}

// Tenants and Go code share a process and a metrics page, and can describe a
// metric differently.
func TestScriptDescriptionsDoNotBreakTheMetricsPage(t *testing.T) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprometheus.New(otelprometheus.WithRegisterer(registry))
	if err != nil {
		t.Fatal(err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	for _, description := range []string{"One text.", "Another text."} {
		logger := slogt.New(t)
		m := NewModule(workertest.NewRecordingWorker(), provider, "dc", logger)
		rt := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("metrics", m)))
		session, loadErr := rt.LoadScript(&scriptrt.Script{Name: "main.star", Contents: `
metrics.define_int_counter("a_counter", "` + description + `")
def main():
    metrics.increment_int_counter("a_counter", 1)
`})
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if runErr := runMain(t, session, 1, nil); runErr != nil {
			t.Fatal(runErr)
		}
	}
	counter, err := provider.Meter("go").Int64Counter("a_counter", metric.WithDescription("From Go."))
	if err != nil {
		t.Fatal(err)
	}
	counter.Add(t.Context(), 1)
	if _, err := registry.Gather(); err != nil {
		t.Error(err)
	}
}

func collected(t *testing.T, reader *sdkmetric.ManualReader, name string) metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == name {
				return m
			}
		}
	}
	return metricdata.Metrics{}
}
