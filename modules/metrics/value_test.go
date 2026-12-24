// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/activity"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

const definitionsStar = `
gauge = metrics.define_int_gauge("a_gauge", "A gauge.")
counter = metrics.define_int_counter("a_counter", "A counter.")
histogram = metrics.define_float_histogram("a_histogram", "A histogram.", [1.0, 5.0])
`

// scriptRun runs main() of a script that load()s definitionsStar.
type scriptRun struct {
	module  *Module
	reader  *sdkmetric.ManualReader
	version workflow.Version
	// defined, when set, runs before the script loads, as Go modules do.
	defined func()
	// loaded, when set, runs between the script's load and main().
	loaded func()
}

func newScriptRun() *scriptRun {
	return &scriptRun{reader: sdkmetric.NewManualReader(), version: 1}
}

// load returns the workflow that runs main(), and the worker with the module's activities.
func (r *scriptRun) load(t *testing.T, body string) (func(workflow.Context) error, *workertest.RecordingWorker) {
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
	session, err := rt.LoadScript(&scriptrt.Script{Name: "main.star", Contents: `load("definitions.star", "gauge", "counter", "histogram")
def main():
` + body}, scriptrt.WithScriptSource(source))
	if err != nil {
		t.Fatal(err)
	}
	main, err := session.GetGlobal("main")
	if err != nil {
		t.Fatal(err)
	}
	if r.loaded != nil {
		r.loaded()
	}
	return func(ctx workflow.Context) error {
		ctx = tenantcontext.WithTenantID(ctx, "a-tenant")
		_, err := session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		return err
	}, w
}

func (r *scriptRun) run(t *testing.T, body string) error {
	t.Helper()
	main, w := r.load(t, body)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.OnGetVersion("metrics-bypass-activity", workflow.DefaultVersion, workflow.Version(1)).Return(r.version)
	for name, fn := range w.Activities {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	env.ExecuteWorkflow(main)
	return env.GetWorkflowError()
}

// The module's definitions are emptied after the load, so only what the script
// holds can record. Older runs record through an activity.
func TestScriptRecordsThroughTheMetricItHolds(t *testing.T) {
	for name, version := range map[string]workflow.Version{"direct": 1, "through an activity": workflow.DefaultVersion} {
		t.Run(name, func(t *testing.T) {
			r := newScriptRun()
			r.version = version
			r.loaded = func() {
				clear(r.module.definedIntGauges)
				clear(r.module.definedIntCounters)
				clear(r.module.definedFloatHistograms)
			}
			if err := r.run(t, `
    metrics.set_int_gauge(gauge, 7)
    metrics.increment_int_counter(counter, 2, attrs = {"kind": "test"})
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
			if _, ok := got[recordedByNameMetric]; ok {
				t.Error("recording through a value counted as recording by name")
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
    metrics.set_int_gauge(gauge, 7)
    metrics.increment_int_counter(counter, 2)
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

func TestRecordingByNameStillWorksAndIsCounted(t *testing.T) {
	r := newScriptRun()
	if err := r.run(t, `
    metrics.set_int_gauge("a_gauge", 7)
    metrics.increment_int_counter("a_counter", 2)
    metrics.increment_int_counter("a_counter", 2)
    metrics.record_float_histogram("a_histogram", 3.0)
`); err != nil {
		t.Fatal(err)
	}
	got := collectMetricAttrs(t, r.reader)
	for _, metric := range []string{"a_gauge", "a_counter", "a_histogram"} {
		if _, ok := got[metric]; !ok {
			t.Errorf("%s was not recorded", metric)
		}
	}
	if tenant := got[recordedByNameMetric]["tenant"]; tenant != "a-tenant" {
		t.Errorf("recorded by name was counted for tenant %q, want a-tenant", tenant)
	}
	counts := map[string]int64{}
	sum, _ := collected(t, r.reader, recordedByNameMetric).Data.(metricdata.Sum[int64])
	for _, point := range sum.DataPoints {
		metric, _ := point.Attributes.Value("metric")
		counts[metric.AsString()] = point.Value
	}
	if want := map[string]int64{"a_gauge": 1, "a_counter": 2, "a_histogram": 1}; !maps.Equal(counts, want) {
		t.Errorf("recorded by name = %v, want %v", counts, want)
	}
}

// The history stops at the activity, so the replay only succeeds if main() got to
// recording the counter.
func TestReplayDoesNotCountRecordingByNameAgain(t *testing.T) {
	r := newScriptRun()
	main, _ := r.load(t, `    metrics.increment_int_counter("a_counter", 2)`)
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(main, workflow.RegisterOptions{Name: "main"})
	queue := &taskqueuepb.TaskQueue{Name: "queue"}
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), &historypb.History{Events: []*historypb.HistoryEvent{
		{EventId: 1, EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED, Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{
			WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{WorkflowType: &commonpb.WorkflowType{Name: "main"}, TaskQueue: queue},
		}},
		{EventId: 2, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED},
		{EventId: 3, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED, Attributes: &historypb.HistoryEvent_WorkflowTaskStartedEventAttributes{
			WorkflowTaskStartedEventAttributes: &historypb.WorkflowTaskStartedEventAttributes{ScheduledEventId: 2},
		}},
		{EventId: 4, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED, Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{
			WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{ScheduledEventId: 2, StartedEventId: 3},
		}},
		{EventId: 5, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED, Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{
			ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId: "5", ActivityType: &commonpb.ActivityType{Name: "metrics/increment_int_counter"}, TaskQueue: queue, WorkflowTaskCompletedEventId: 4,
			},
		}},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := collected(t, r.reader, recordedByNameMetric).Data; got != nil {
		t.Errorf("a replay counted %+v", got)
	}
}

func TestRecordingRefusesAnotherKindOfMetric(t *testing.T) {
	for call, want := range map[string]string{
		`metrics.set_int_gauge(counter, 1)`:            "expected a gauge",
		`metrics.increment_int_counter(histogram, 1)`:  "expected a counter",
		`metrics.record_float_histogram(gauge, 1.0)`:   "expected a histogram",
		`metrics.increment_int_counter(["a_name"], 1)`: "expected a counter",
	} {
		if err := newScriptRun().run(t, "    "+call); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", call, err, want)
		}
	}
}

func TestScriptsDefineMetricsOnlyWhileTheyLoad(t *testing.T) {
	r := newScriptRun()
	if err := r.run(t, `    metrics.define_int_gauge("late", "A gauge.")`+"\n"); err == nil || !strings.Contains(err.Error(), "metrics.define_int_gauge can only be called while a script loads") {
		t.Errorf("a definition in a workflow returned %v", err)
	}
	if _, ok := r.module.definedIntGauges["late"]; ok {
		t.Error("a refused definition is still recorded by name")
	}
}

func TestREPLLoadsFileThatDefinesMetrics(t *testing.T) {
	logger := slogt.New(t)
	m := NewModule(workertest.NewRecordingWorker(), sdkmetric.NewMeterProvider(), "dc", logger)
	rt := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("metrics", m)))
	repl := scriptrt.NewREPLSession(rt, func(_ context.Context, name string) (*scriptrt.Script, error) {
		return &scriptrt.Script{Name: name, Contents: definitionsStar}, nil
	})
	if _, _, err := repl.Execute(`load("definitions.star", "gauge")`); err != nil {
		t.Fatal(err)
	}
	if got, _, err := repl.Execute("gauge.name"); err != nil || got.String() != `"a_gauge"` {
		t.Errorf("gauge.name = %v, %v", got, err)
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
