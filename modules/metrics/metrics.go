// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/*
The metrics package exposes the ability to define and push metrics via OpenTelemetry.

When defining new metrics, please conform to the naming convention at
https://opentelemetry.io/docs/specs/semconv/general/metrics/
*/
package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"

	"go.opentelemetry.io/otel/metric"
)

// Per-instrument-type definition records carried by the script-side defined*
// maps. Each holds the metadata the worker needs to lazily register the OTEL
// instrument on first use.
type (
	intGaugeDef struct {
		description string
	}
	intCounterDef struct {
		description string
	}
	floatHistogramDef struct {
		description string
		boundaries  []float64
	}
)

// IntGauge, IntCounter and FloatHistogram are the metrics that define_* returns.
// A script records through the value it holds. An empty description is still looked
// up in the module's defined* maps.
type (
	IntGauge struct {
		Name        string
		Description string
	}
	IntCounter struct {
		Name        string
		Description string
	}
	FloatHistogram struct {
		Name        string
		Description string
		Boundaries  []float64
	}
)

func (g *IntGauge) Attrs() scriptrt.StarDict       { return nameAttr(g.Name) }
func (c *IntCounter) Attrs() scriptrt.StarDict     { return nameAttr(c.Name) }
func (h *FloatHistogram) Attrs() scriptrt.StarDict { return nameAttr(h.Name) }

func nameAttr(name string) scriptrt.StarDict {
	return scriptrt.StarDict{"name": scriptrt.MakeStarValue("The name of the metric.", name)}
}

// recordedByNameMetric counts the metrics that scripts still record by name. A run
// that has yet to record by name does not show in it.
const recordedByNameMetric = "maestro_metric_recorded_by_name_total"

// Module represents the metrics module.
//
// State is split across two roles, both per-instance:
//
//   - Definition tracking (defined*): populated by define_* and by Go modules,
//     and read when a metric is recorded by name, to check that it was declared
//     and to forward the description in the activity payload. A script that
//     records through the metric it holds needs this only when the description
//     is empty. Lives on whatever instance handles the script's Starlark calls.
//
//   - Activity-side OTEL instrument cache (intGauges, intCounters,
//     floatHistograms): populated lazily by Set/Increment/Record activities on
//     first use. Lives on the worker-side instance handling the activity.
//
// The activity payload carries the description so a worker that hasn't yet
// seen the metric can register the OTEL instrument on the fly. This avoids
// any need for shared state across module instances and makes set-without-
// define a fast script-side error rather than a retry-storm activity error.
type Module struct {
	setIntGaugeFn          temporalutil.ExecuteActivityFunc[SetIntGaugeArgs, SetIntGaugeResult]
	incrementIntCounterFn  temporalutil.ExecuteActivityFunc[IncrementIntCounterArgs, IncrementIntCounterResult]
	recordFloatHistogramFn temporalutil.ExecuteActivityFunc[RecordFloatHistogramArgs, RecordFloatHistogramResult]
	definedIntGauges       map[string]intGaugeDef
	definedIntCounters     map[string]intCounterDef
	definedFloatHistograms map[string]floatHistogramDef
	// definitionsLock guards the defined* maps. Note: using sync.Mutex here is
	// technically incorrect for the script-side path because define_* runs
	// inside a workflow goroutine and workflow code is supposed to be
	// deterministic — workflow.Mutex is the correct primitive. We use
	// sync.Mutex because workflow.Mutex requires a workflow.Context to
	// initialize, which isn't available at module construction time. In
	// practice this is safe because the lock is only held briefly across
	// pure-Go map operations with no scheduling decisions; if that changes
	// (or the determinism checker becomes stricter), revisit.
	definitionsLock sync.Mutex

	intGauges       map[string]*telemetry.TimestampedIntGauge
	intCounters     map[string]metric.Int64Counter
	floatHistograms map[string]metric.Float64Histogram
	// instrumentsLock guards the OTEL instrument caches. It is acquired from
	// both the activity path (Set/Increment/Record via ensure*) and, since the
	// *FromWorkflow bypass path also registers instruments through ensure*, from
	// workflow code. Using sync.Mutex from workflow code carries the same caveat
	// documented on definitionsLock: workflow.Mutex would be the strictly
	// correct primitive, but it needs a workflow.Context unavailable at
	// construction time. It is safe in practice because the lock is only held
	// briefly across pure-Go map operations plus a one-time instrument
	// registration, with no scheduling decisions; revisit if that changes.
	instrumentsLock sync.Mutex

	meter      metric.Meter
	datacenter string
	logger     *slog.Logger
	// bgCtx is a long-lived background context used by the *FromWorkflow
	// bypass helpers when calling OTel record methods. The context.* call to
	// build it lives in NewModule (not workflow code) so the workflowcheck
	// linter's reportStdContextCalls pass leaves it alone.
	bgCtx context.Context
}

// tenantAttr names the tenant a recording belongs to. datacenter_name carries
// the tenant's configured datacenter, which is not the tenant's identity and is
// not unique across tenants, so tenant is emitted alongside it rather than
// replacing it.
func tenantAttr(ctx context.Context) attribute.KeyValue {
	return attribute.String("tenant", tenantcontext.ResolveMetricTenant(tenantcontext.ExecutionTenantIdentityFromContext(ctx)))
}

// tenantAttrFromWorkflow is the bypass-path counterpart to tenantAttr. It reads
// only propagated workflow context values, so it stays deterministic across
// replays.
func tenantAttrFromWorkflow(ctx workflow.Context) attribute.KeyValue {
	return attribute.String("tenant", tenantcontext.ResolveMetricTenant(tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx)))
}

// NewModule creates a new metrics module
func NewModule(w worker.Worker, mp metric.MeterProvider, datacenter string, logger *slog.Logger) *Module {
	meter := mp.Meter(
		"maestro-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	m := &Module{
		definedIntGauges:       map[string]intGaugeDef{},
		definedIntCounters:     map[string]intCounterDef{},
		definedFloatHistograms: map[string]floatHistogramDef{},
		intGauges:              map[string]*telemetry.TimestampedIntGauge{},
		intCounters:            map[string]metric.Int64Counter{},
		floatHistograms:        map[string]metric.Float64Histogram{},
		meter:                  meter,
		datacenter:             datacenter,
		logger:                 logger.With("module", "metrics"),
	}

	// bgCtx backs the *FromWorkflow bypass helpers' OTel record calls, which
	// require a context.Context but must not use the workflow.Context (OTel is
	// not deterministic workflow state). context.Background() is pure and has no
	// side effect; the directive suppresses constructorcheck, which conservatively
	// forbids context.Background() in constructors.
	//constructorcheck:ignore
	m.bgCtx = context.Background()

	// Register the gauge setting activity
	m.setIntGaugeFn = temporalutil.RegisterActivity(w, "metrics", "set_int_gauge", m.SetIntGauge, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 5 * time.Minute,
	})

	m.incrementIntCounterFn = temporalutil.RegisterActivity(w, "metrics", "increment_int_counter", m.IncrementIntCounter, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 5 * time.Minute,
	})

	m.recordFloatHistogramFn = temporalutil.RegisterActivity(w, "metrics", "record_float_histogram", m.RecordFloatHistogram, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 5 * time.Minute,
	})

	return m
}

func (m *Module) Doc() string {
	return "This module provides utilities for recording workflow metrics."
}

func (m *Module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A gauge from define_int_gauge.", &IntGauge{}),
		scriptrt.MakeStarType("A counter from define_int_counter.", &IntCounter{}),
		scriptrt.MakeStarType("A histogram from define_float_histogram.", &FloatHistogram{}),
	}
}

func (m *Module) Bindings() scriptrt.StarDict {
	return scriptrt.StarDict{
		"define_int_gauge": scriptrt.MakeStarFn(
			"Defines a new integer gauge metric.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The name of the metric."},
				{Name: "description", Doc: "The description of the metric."},
			},
			[]scriptrt.Return{
				{Name: "gauge", Doc: "The gauge to pass to set_int_gauge."},
			},
			func(t *starlark.Thread, name, description string) (*IntGauge, error) {
				_, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if ok {
					return nil, errors.New("cannot call define_int_gauge from temporal workflow")
				}

				if !scriptrt.IsValidation(t) {
					if err := m.DefineIntGauge(name, description); err != nil {
						return nil, err
					}
				}
				return &IntGauge{Name: name, Description: description}, nil
			},
			scriptrt.AllowDuringValidation(),
		),
		"set_int_gauge": scriptrt.MakeStarFn(
			"Sets the value of an integer gauge metric.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The gauge that define_int_gauge returned. Passing its name is deprecated."},
				{Name: "value", Doc: "The value to set."},
				{Name: "attrs", Doc: "A dict of attribute key-value pairs.", Optional: true, Default: map[string]string{}},
			},
			[]scriptrt.Return{
				{Name: "count", Doc: "The value of the metric."},
			},
			func(ctx workflow.Context, gauge any, value int64, attrMap map[string]string) (int64, error) {
				args := SetIntGaugeArgs{GaugeValue: value, AttributeValues: attrMap}
				switch g := gauge.(type) {
				case *IntGauge:
					args.GaugeName, args.GaugeDescription = g.Name, g.Description
				case string:
					args.GaugeName = g
					m.countRecordedByName(ctx, g)
				default:
					return 0, fmt.Errorf("expected a gauge or its name, got %T", gauge)
				}
				resp, err := m.SetIntGaugeFromWorkflow(ctx, args)
				if err != nil {
					return 0, fmt.Errorf("failed to set int gauge: %w", err)
				}
				return resp.Count, err
			},
		),
		"define_int_counter": scriptrt.MakeStarFn(
			"Defines a new integer counter metric.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The name of the metric."},
				{Name: "description", Doc: "The description of the metric."},
			},
			[]scriptrt.Return{
				{Name: "counter", Doc: "The counter to pass to increment_int_counter."},
			},
			func(t *starlark.Thread, name, description string) (*IntCounter, error) {
				_, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if ok {
					return nil, errors.New("cannot call define_int_counter from temporal workflow")
				}

				if !scriptrt.IsValidation(t) {
					if err := m.DefineIntCounter(name, description); err != nil {
						return nil, err
					}
				}
				return &IntCounter{Name: name, Description: description}, nil
			},
			scriptrt.AllowDuringValidation(),
		),
		"increment_int_counter": scriptrt.MakeStarFn(
			"Increments an integer counter metric.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The counter that define_int_counter returned. Passing its name is deprecated."},
				{Name: "value", Doc: "The value to increment the metric by."},
				{Name: "attrs", Doc: "A dict of attribute key-value pairs.", Optional: true, Default: map[string]string{}},
			},
			[]scriptrt.Return{
				{Name: "count", Doc: "The count value of the metric."},
			},
			func(ctx workflow.Context, counter any, value int64, attrMap map[string]string) (int64, error) {
				args := IncrementIntCounterArgs{IncrementValue: value, AttributeValues: attrMap}
				switch c := counter.(type) {
				case *IntCounter:
					args.CounterName, args.CounterDescription = c.Name, c.Description
				case string:
					args.CounterName = c
					m.countRecordedByName(ctx, c)
				default:
					return 0, fmt.Errorf("expected a counter or its name, got %T", counter)
				}
				resp, err := m.IncrementIntCounterFromWorkflow(ctx, args)
				if err != nil {
					return 0, fmt.Errorf("failed to increment int counter: %w", err)
				}
				return resp.Count, err
			},
		),
		"define_float_histogram": scriptrt.MakeStarFn(
			"Defines a new float histogram metric.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The name of the metric."},
				{Name: "description", Doc: "The description of the metric."},
				{Name: "boundaries", Doc: "The boundaries of the histogram."},
			},
			[]scriptrt.Return{
				{Name: "histogram", Doc: "The histogram to pass to record_float_histogram."},
			},
			func(t *starlark.Thread, name, description string, boundaries []float64) (*FloatHistogram, error) {
				_, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if ok {
					return nil, errors.New("cannot call define_histogram from temporal workflow")
				}

				if err := checkBoundaries(boundaries); err != nil {
					return nil, err
				}
				if !scriptrt.IsValidation(t) {
					if err := m.DefineFloatHistogram(name, description, boundaries); err != nil {
						return nil, err
					}
				}
				return &FloatHistogram{Name: name, Description: description, Boundaries: boundaries}, nil
			},
			scriptrt.AllowDuringValidation(),
		),
		"record_float_histogram": scriptrt.MakeStarFn(
			"Records a value in a float histogram metric.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The histogram that define_float_histogram returned. Passing its name is deprecated."},
				{Name: "value", Doc: "The value to record."},
				{Name: "attrs", Doc: "A dict of attribute key-value pairs.", Optional: true, Default: map[string]string{}},
			},
			[]scriptrt.Return{
				{Name: "value", Doc: "The recorded value."},
			},
			func(ctx workflow.Context, histogram any, value float64, attrMap map[string]string) (float64, error) {
				args := RecordFloatHistogramArgs{Value: value, AttributeValues: attrMap}
				switch h := histogram.(type) {
				case *FloatHistogram:
					args.HistogramName, args.HistogramDescription, args.HistogramBoundaries = h.Name, h.Description, h.Boundaries
				case string:
					args.HistogramName = h
					m.countRecordedByName(ctx, h)
				default:
					return 0, fmt.Errorf("expected a histogram or its name, got %T", histogram)
				}
				resp, err := m.RecordFloatHistogramFromWorkflow(ctx, args)
				if err != nil {
					return 0, fmt.Errorf("failed to record float histogram: %w", err)
				}
				return resp.Value, err
			},
		),
	}
}

func (m *Module) countRecordedByName(ctx workflow.Context, name string) {
	if workflow.IsReplaying(ctx) {
		return
	}
	counter, err := m.ensureIntCounter(recordedByNameMetric, "Metrics that scripts still record by name")
	if err != nil {
		workflow.GetLogger(ctx).Error("couldn't count a metric recorded by name", "name", name, "error", err)
		return
	}
	counter.Add(m.bgCtx, 1, metric.WithAttributes(attribute.String("metric", name), tenantAttrFromWorkflow(ctx)))
}

// DefineIntGauge defines a new integer metric of type gauge.
// A gague value can go up or down.
//
// Please conform to the naming convention at
// https://opentelemetry.io/docs/specs/semconv/general/metrics/
func (m *Module) DefineIntGauge(name, description string) error {
	m.definitionsLock.Lock()
	defer m.definitionsLock.Unlock()
	if _, exists := m.definedIntGauges[name]; exists {
		return nil
	}
	m.definedIntGauges[name] = intGaugeDef{description: description}
	return nil
}

type (
	// SetIntGaugeArgs is the activity payload. GaugeDescription comes
	// from the gauge the script holds or, for a name, from the module's defined
	// map, so the activity-side worker can lazy-register the OTEL instrument.
	SetIntGaugeArgs struct {
		GaugeName        string
		GaugeDescription string
		GaugeValue       int64
		AttributeValues  map[string]string
	}
	SetIntGaugeResult struct {
		Count int64
	}
)

// SetIntGauge is the activity entry point. Lazily creates the OTEL gauge on
// first use using args.GaugeDescription (populated either by
// SetIntGaugeFromWorkflow or by direct callers via lookup of the module's
// defined map).
//
// Please conform to the naming convention at
// https://opentelemetry.io/docs/specs/semconv/general/metrics/
func (m *Module) SetIntGauge(ctx context.Context, args SetIntGaugeArgs) (*SetIntGaugeResult, error) {
	if m == nil {
		// This nil check is only for test workaround. We don't expect this to be nil in production.
		// Ideally we should log, but we don't have any logger accessible here.
		return &SetIntGaugeResult{Count: args.GaugeValue}, nil
	}
	gauge, err := m.ensureIntGauge(args.GaugeName, args.GaugeDescription)
	if err != nil {
		return nil, err
	}
	attrs := []attribute.KeyValue{}
	for attributeName, attributeValue := range args.AttributeValues {
		attrs = append(attrs, attribute.String(attributeName, attributeValue))
	}
	attrs = append(attrs, attribute.String("datacenter_name", m.datacenter), tenantAttr(ctx))
	gauge.Record(ctx, args.GaugeValue, metric.WithAttributes(attrs...))
	return &SetIntGaugeResult{Count: args.GaugeValue}, nil
}

// ensureIntGauge returns a registered OTEL gauge for this module instance,
// creating it on demand. description is used only on first registration.
// If description is empty, falls back to the module's defined map (covering
// in-process direct callers that don't pass a description). Errors are not
// fatal to the caller — see SetIntGauge.
func (m *Module) ensureIntGauge(name, description string) (*telemetry.TimestampedIntGauge, error) {
	m.instrumentsLock.Lock()
	defer m.instrumentsLock.Unlock()
	if g, ok := m.intGauges[name]; ok {
		return g, nil
	}
	if description == "" {
		m.definitionsLock.Lock()
		def, ok := m.definedIntGauges[name]
		m.definitionsLock.Unlock()
		if !ok {
			return nil, fmt.Errorf("metric %q not defined", name)
		}
		description = def.description
	}
	g, err := telemetry.NewTimestampedIntGauge(m.meter, telemetry.TimestampedIntGaugeConfig{
		GaugeName:        name,
		GaugeDescription: description,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to register int gauge %q: %w", name, err)
	}
	m.intGauges[name] = g
	return g, nil
}

// shouldBypassActivityScheduling returns true on workflow runs that may record
// metrics directly through OTel instead of scheduling the metrics/* activity.
//
// The shared change-ID makes the rollout atomic per workflow run: pre-gate
// in-flight runs return DefaultVersion at every prior call site and re-issue
// the historic ExecuteActivity command, while post-gate runs record a single
// MarkerRecorded event on the first metric call and bypass activity scheduling
// for that and every subsequent call.
func (m *Module) shouldBypassActivityScheduling(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, "metrics-bypass-activity", workflow.DefaultVersion, 1) == 1
}

// setIntGaugeBypass records a gauge directly through the underlying OTel
// instrument, skipping activity scheduling. The instrument is registered on
// demand via ensureIntGauge (from args, or else the defined map), since on
// the bypass path no activity ever populates the instrument cache.
// workflow.DeterministicKeys gives sorted iteration that workflowcheck
// accepts; an explicit timestamp through TimestampedIntGauge.RecordAt avoids
// the time.Now call inside the default Record path that workflowcheck would
// otherwise flag.
//
// Lookup failure is logged-and-skipped rather than errored, because
// m.intGauges state depends on worker process state (not workflow history)
// and could legitimately differ between original execution and replay. The
// IsReplaying check is inside this helper so the workflow function returns
// the same Result and error in both runs regardless of when emission is
// suppressed.
func (m *Module) setIntGaugeBypass(ctx workflow.Context, args SetIntGaugeArgs) (*SetIntGaugeResult, error) {
	gauge, err := m.ensureIntGauge(args.GaugeName, args.GaugeDescription)
	if err != nil {
		workflow.GetLogger(ctx).Error("metric not defined, skipping bypass emission", "name", args.GaugeName, "error", err)
		return &SetIntGaugeResult{Count: args.GaugeValue}, nil
	}
	if workflow.IsReplaying(ctx) {
		return &SetIntGaugeResult{Count: args.GaugeValue}, nil
	}
	attrs := make([]attribute.KeyValue, 0, len(args.AttributeValues)+3)
	for _, k := range workflow.DeterministicKeys(args.AttributeValues) {
		attrs = append(attrs, attribute.String(k, args.AttributeValues[k]))
	}
	attrs = append(attrs, attribute.String("datacenter_name", m.datacenter), tenantAttrFromWorkflow(ctx))
	gauge.RecordAt(m.bgCtx, args.GaugeValue, workflow.Now(ctx), metric.WithAttributes(attrs...))
	return &SetIntGaugeResult{Count: args.GaugeValue}, nil
}

// SetIntGaugeFromWorkflow records a gauge from a Temporal workflow.
//
// Post-gate runs bypass activity scheduling and record through the same OTel
// instrument used by SetIntGauge, including the TimestampedIntGauge companion
// "_last_updated_timestamp" series. The bypass path uses workflow.Now(ctx) for
// the timestamp so emission is deterministic across replays. The bypass
// helper itself owns the IsReplaying suppression so the workflow function's
// observable behaviour stays consistent across runs.
//
// Pre-gate in-flight runs continue to schedule the metrics/set_int_gauge
// activity so their history matches on replay.
func (m *Module) SetIntGaugeFromWorkflow(ctx workflow.Context, args SetIntGaugeArgs) (*SetIntGaugeResult, error) {
	if m == nil {
		workflow.GetLogger(ctx).Error("metrics module is nil, skipping set_int_gauge from workflow", "args", args)
		return &SetIntGaugeResult{Count: args.GaugeValue}, nil
	}
	if !m.shouldBypassActivityScheduling(ctx) {
		if args.GaugeDescription == "" {
			m.definitionsLock.Lock()
			def, ok := m.definedIntGauges[args.GaugeName]
			m.definitionsLock.Unlock()
			if !ok {
				return nil, fmt.Errorf("metric %q not defined", args.GaugeName)
			}
			args.GaugeDescription = def.description
		}
		return m.setIntGaugeFn(ctx, args).Get(ctx)
	}
	return m.setIntGaugeBypass(ctx, args)
}

func (m *Module) DefineIntCounter(name, description string) error {
	m.definitionsLock.Lock()
	defer m.definitionsLock.Unlock()
	if _, exists := m.definedIntCounters[name]; exists {
		return nil
	}
	m.definedIntCounters[name] = intCounterDef{description: description}
	return nil
}

type (
	IncrementIntCounterArgs struct {
		CounterName        string
		CounterDescription string
		IncrementValue     int64
		AttributeValues    map[string]string
	}
	IncrementIntCounterResult struct {
		Count int64
	}
)

// IncrementIntCounter is the activity entry point. Lazily creates the OTEL
// counter on first use using args.CounterDescription (populated either by
// IncrementIntCounterFromWorkflow or by direct callers via lookup of the
// module's defined map).
//
// Please conform to the naming convention at
// https://opentelemetry.io/docs/specs/semconv/general/metrics/
func (m *Module) IncrementIntCounter(ctx context.Context, args IncrementIntCounterArgs) (*IncrementIntCounterResult, error) {
	if m == nil {
		// This nil check is only for test workaround. We don't expect this to be nil in production.
		// Ideally we should log, but we don't have any logger accessible here.
		return &IncrementIntCounterResult{Count: args.IncrementValue}, nil
	}
	if args.IncrementValue < 0 {
		return nil, fmt.Errorf("Metric %s is a counter and cannot be decremented, negative value %v is not allowed", args.CounterName, args.IncrementValue)
	}
	counter, err := m.ensureIntCounter(args.CounterName, args.CounterDescription)
	if err != nil {
		return nil, err
	}
	attrs := []attribute.KeyValue{}
	for attributeName, attributeValue := range args.AttributeValues {
		attrs = append(attrs, attribute.String(attributeName, attributeValue))
	}
	attrs = append(attrs, attribute.String("datacenter_name", m.datacenter), tenantAttr(ctx))
	counter.Add(ctx, args.IncrementValue, metric.WithAttributes(attrs...))
	return &IncrementIntCounterResult{Count: args.IncrementValue}, nil
}

// ensureIntCounter — see ensureIntGauge.
func (m *Module) ensureIntCounter(name, description string) (metric.Int64Counter, error) {
	m.instrumentsLock.Lock()
	defer m.instrumentsLock.Unlock()
	if c, ok := m.intCounters[name]; ok {
		return c, nil
	}
	if description == "" {
		m.definitionsLock.Lock()
		def, ok := m.definedIntCounters[name]
		m.definitionsLock.Unlock()
		if !ok {
			return nil, fmt.Errorf("metric %q not defined", name)
		}
		description = def.description
	}
	c, err := m.meter.Int64Counter(name, metric.WithDescription(description))
	if err != nil {
		return nil, fmt.Errorf("failed to register int counter %q: %w", name, err)
	}
	m.intCounters[name] = c
	return c, nil
}

// incrementIntCounterBypass increments a counter directly through the underlying
// OTel instrument, skipping activity scheduling. The instrument is registered
// on demand via ensureIntCounter (from args, or else the defined map),
// since on the bypass path no activity ever populates the instrument cache.
// workflow.DeterministicKeys gives sorted iteration that workflowcheck accepts.
//
// The negative-value check runs first so the error outcome depends only on
// args (deterministic across replays). Lookup failure is logged-and-skipped
// rather than errored, because instrument state depends on worker process
// state (not workflow history) and could legitimately differ between original
// execution and replay. The IsReplaying check is inside this helper so the
// workflow function returns the same Result and error in both runs regardless
// of when emission is suppressed.
func (m *Module) incrementIntCounterBypass(ctx workflow.Context, args IncrementIntCounterArgs) (*IncrementIntCounterResult, error) {
	if args.IncrementValue < 0 {
		return nil, fmt.Errorf("Metric %s is a counter and cannot be decremented, negative value %v is not allowed", args.CounterName, args.IncrementValue)
	}
	counter, err := m.ensureIntCounter(args.CounterName, args.CounterDescription)
	if err != nil {
		workflow.GetLogger(ctx).Error("counter not defined, skipping bypass emission", "name", args.CounterName, "error", err)
		return &IncrementIntCounterResult{Count: args.IncrementValue}, nil
	}
	if workflow.IsReplaying(ctx) {
		return &IncrementIntCounterResult{Count: args.IncrementValue}, nil
	}
	attrs := make([]attribute.KeyValue, 0, len(args.AttributeValues)+3)
	for _, k := range workflow.DeterministicKeys(args.AttributeValues) {
		attrs = append(attrs, attribute.String(k, args.AttributeValues[k]))
	}
	attrs = append(attrs, attribute.String("datacenter_name", m.datacenter), tenantAttrFromWorkflow(ctx))
	counter.Add(m.bgCtx, args.IncrementValue, metric.WithAttributes(attrs...))
	return &IncrementIntCounterResult{Count: args.IncrementValue}, nil
}

// IncrementIntCounterFromWorkflow increments a counter from a Temporal
// workflow.
//
// Post-gate runs bypass activity scheduling and record on the same OTel
// instrument used by IncrementIntCounter, with the same datacenter_name/tenant
// tag injection. The bypass helper owns the IsReplaying suppression so error
// semantics stay consistent across replays.
//
// Pre-gate in-flight runs continue to schedule the metrics/increment_int_counter
// activity so their history matches on replay.
func (m *Module) IncrementIntCounterFromWorkflow(ctx workflow.Context, args IncrementIntCounterArgs) (*IncrementIntCounterResult, error) {
	if m == nil {
		workflow.GetLogger(ctx).Error("metrics module is nil, skipping increment_int_counter from workflow", "args", args)
		return &IncrementIntCounterResult{Count: args.IncrementValue}, nil
	}
	if !m.shouldBypassActivityScheduling(ctx) {
		if args.CounterDescription == "" {
			m.definitionsLock.Lock()
			def, ok := m.definedIntCounters[args.CounterName]
			m.definitionsLock.Unlock()
			if !ok {
				return nil, fmt.Errorf("metric %q not defined", args.CounterName)
			}
			args.CounterDescription = def.description
		}
		return m.incrementIntCounterFn(ctx, args).Get(ctx)
	}
	return m.incrementIntCounterBypass(ctx, args)
}

// DefineFloatHistogram defines a new histogram metric with float64 values.
// A histogram records the distribution of values over time.
//
// Please conform to the naming convention at
// https://opentelemetry.io/docs/specs/semconv/general/metrics/
func (m *Module) DefineFloatHistogram(name, description string, boundaries []float64) error {
	if err := checkBoundaries(boundaries); err != nil {
		return err
	}
	m.definitionsLock.Lock()
	defer m.definitionsLock.Unlock()
	if _, exists := m.definedFloatHistograms[name]; exists {
		return nil
	}
	m.definedFloatHistograms[name] = floatHistogramDef{description: description, boundaries: boundaries}
	return nil
}

func checkBoundaries(boundaries []float64) error {
	if len(boundaries) == 0 {
		return errors.New("boundaries must be set")
	}
	return nil
}

type (
	RecordFloatHistogramArgs struct {
		HistogramName        string
		HistogramDescription string
		HistogramBoundaries  []float64
		Value                float64
		AttributeValues      map[string]string
	}
	RecordFloatHistogramResult struct {
		Value float64
	}
)

// RecordFloatHistogram is the activity entry point. Lazily creates the OTEL
// histogram on first use using args.HistogramDescription and
// args.HistogramBoundaries (populated either by RecordFloatHistogramFromWorkflow
// or by direct callers via lookup of the module's defined map).
//
// Please conform to the naming convention at
// https://opentelemetry.io/docs/specs/semconv/general/metrics/
func (m *Module) RecordFloatHistogram(ctx context.Context, args RecordFloatHistogramArgs) (*RecordFloatHistogramResult, error) {
	if m == nil {
		// This nil check is only for test workaround. We don't expect this to be nil in production.
		// Ideally we should log, but we don't have any logger accessible here.
		return &RecordFloatHistogramResult{Value: args.Value}, nil
	}
	histogram, err := m.ensureFloatHistogram(args.HistogramName, args.HistogramDescription, args.HistogramBoundaries)
	if err != nil {
		return nil, err
	}
	attrs := []attribute.KeyValue{}
	for attributeName, attributeValue := range args.AttributeValues {
		attrs = append(attrs, attribute.String(attributeName, attributeValue))
	}
	attrs = append(attrs, attribute.String("datacenter_name", m.datacenter), tenantAttr(ctx))
	histogram.Record(ctx, args.Value, metric.WithAttributes(attrs...))
	return &RecordFloatHistogramResult{Value: args.Value}, nil
}

// ensureFloatHistogram — see ensureIntGauge.
func (m *Module) ensureFloatHistogram(name, description string, boundaries []float64) (metric.Float64Histogram, error) {
	m.instrumentsLock.Lock()
	defer m.instrumentsLock.Unlock()
	if h, ok := m.floatHistograms[name]; ok {
		return h, nil
	}
	if description == "" || len(boundaries) == 0 {
		m.definitionsLock.Lock()
		def, ok := m.definedFloatHistograms[name]
		m.definitionsLock.Unlock()
		if !ok {
			return nil, fmt.Errorf("metric %q not defined", name)
		}
		if description == "" {
			description = def.description
		}
		if len(boundaries) == 0 {
			boundaries = def.boundaries
		}
	}
	h, err := m.meter.Float64Histogram(
		name,
		metric.WithDescription(description),
		metric.WithExplicitBucketBoundaries(boundaries...),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to register float histogram %q: %w", name, err)
	}
	m.floatHistograms[name] = h
	return h, nil
}

// recordFloatHistogramBypass records a histogram value directly through the
// underlying OTel instrument, skipping activity scheduling. The instrument is
// registered on demand via ensureFloatHistogram (from args, or else the
// defined map), which preserves the custom bucket boundaries from
// DefineFloatHistogram, since on the bypass path no activity ever populates
// the instrument cache. workflow.DeterministicKeys gives sorted iteration that
// workflowcheck accepts.
//
// Lookup failure is logged-and-skipped rather than errored, because instrument
// state depends on worker process state (not workflow history) and could
// legitimately differ between original execution and replay. The IsReplaying
// check is inside this helper so the workflow function returns the same Result
// and error in both runs regardless of when emission is suppressed.
func (m *Module) recordFloatHistogramBypass(ctx workflow.Context, args RecordFloatHistogramArgs) (*RecordFloatHistogramResult, error) {
	histogram, err := m.ensureFloatHistogram(args.HistogramName, args.HistogramDescription, args.HistogramBoundaries)
	if err != nil {
		workflow.GetLogger(ctx).Error("histogram not defined, skipping bypass emission", "name", args.HistogramName, "error", err)
		return &RecordFloatHistogramResult{Value: args.Value}, nil
	}
	if workflow.IsReplaying(ctx) {
		return &RecordFloatHistogramResult{Value: args.Value}, nil
	}
	attrs := make([]attribute.KeyValue, 0, len(args.AttributeValues)+3)
	for _, k := range workflow.DeterministicKeys(args.AttributeValues) {
		attrs = append(attrs, attribute.String(k, args.AttributeValues[k]))
	}
	attrs = append(attrs, attribute.String("datacenter_name", m.datacenter), tenantAttrFromWorkflow(ctx))
	histogram.Record(m.bgCtx, args.Value, metric.WithAttributes(attrs...))
	return &RecordFloatHistogramResult{Value: args.Value}, nil
}

// RecordFloatHistogramFromWorkflow records a histogram value from a Temporal
// workflow.
//
// Post-gate runs bypass activity scheduling and record on the same OTel
// instrument used by RecordFloatHistogram, with the same datacenter_name/tenant
// tag injection and the same custom bucket boundaries from DefineFloatHistogram. The bypass helper owns the IsReplaying suppression
// so error semantics stay consistent across replays.
//
// Pre-gate in-flight runs continue to schedule the metrics/record_float_histogram
// activity so their history matches on replay.
func (m *Module) RecordFloatHistogramFromWorkflow(ctx workflow.Context, args RecordFloatHistogramArgs) (*RecordFloatHistogramResult, error) {
	if m == nil {
		workflow.GetLogger(ctx).Error("metrics module is nil, skipping record_float_histogram from workflow", "args", args)
		return &RecordFloatHistogramResult{Value: args.Value}, nil
	}
	if !m.shouldBypassActivityScheduling(ctx) {
		if len(args.HistogramBoundaries) == 0 {
			m.definitionsLock.Lock()
			def, ok := m.definedFloatHistograms[args.HistogramName]
			m.definitionsLock.Unlock()
			if !ok {
				return nil, fmt.Errorf("metric %q not defined", args.HistogramName)
			}
			args.HistogramDescription = def.description
			args.HistogramBoundaries = def.boundaries
		}
		return m.recordFloatHistogramFn(ctx, args).Get(ctx)
	}
	return m.recordFloatHistogramBypass(ctx, args)
}
