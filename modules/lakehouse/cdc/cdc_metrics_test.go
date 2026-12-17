// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pglogrepl"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
)

// newTestCDCMetrics registers the CDC instruments on a meter that a manual
// reader collects, with a fixed clock for the lag samples.
func newTestCDCMetrics(t *testing.T, now time.Time) (*cdcMetrics, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m, err := newCDCMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatalf("newCDCMetrics: %v", err)
	}
	m.now = func() time.Time { return now }
	return m, reader
}

func collectCDCMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	out := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

// cdcCounterValue is the value of the counter's data point whose attribute
// key has the given value; ok is false when there is no such point.
func cdcCounterValue(t *testing.T, ms map[string]metricdata.Metrics, name, key, value string) (int64, bool) {
	t.Helper()
	m, found := ms[name]
	if !found {
		return 0, false
	}
	sum, isSum := m.Data.(metricdata.Sum[int64])
	if !isSum {
		t.Fatalf("%s is %T, want an int64 sum", name, m.Data)
	}
	for _, dp := range sum.DataPoints {
		if v, has := dp.Attributes.Value(attribute.Key(key)); has && v.AsString() == value {
			return dp.Value, true
		}
	}
	return 0, false
}

// cdcGaugeValue is the gauge's only data point; ok is false when the gauge
// was never recorded.
func cdcGaugeValue(t *testing.T, ms map[string]metricdata.Metrics, name string) (int64, bool) {
	t.Helper()
	m, found := ms[name]
	if !found {
		return 0, false
	}
	g, isGauge := m.Data.(metricdata.Gauge[int64])
	if !isGauge {
		t.Fatalf("%s is %T, want an int64 gauge", name, m.Data)
	}
	if len(g.DataPoints) != 1 {
		t.Fatalf("%s has %d data points, want 1", name, len(g.DataPoints))
	}
	dp := g.DataPoints[0]
	for _, key := range []string{"datacenter_name", "tenant"} {
		if !dp.Attributes.HasValue(attribute.Key(key)) {
			t.Fatalf("%s lacks the %s attribute", name, key)
		}
	}
	return dp.Value, true
}

func TestCDCProbeOutcome(t *testing.T) {
	cases := []struct {
		name string
		res  cdcProbeResult
		want string
	}{
		{"no manifest", cdcProbeResult{}, cdcProbeBootstrapping},
		{"manifest, slot not created yet", cdcProbeResult{ManifestExists: true}, cdcProbeBootstrapping},
		{"seed in progress", cdcProbeResult{ManifestExists: true, HasC: true, SlotExists: true}, cdcProbeSeeding},
		{"healthy", cdcProbeResult{ManifestExists: true, HasC: true, SlotExists: true, SeedComplete: true}, cdcProbeHealthy},
		{"slot invalidated", cdcProbeResult{ManifestExists: true, HasC: true, SlotExists: true, SlotLost: true, SeedComplete: true}, cdcProbeSlotLost},
		{"slot gone after the seed", cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true}, cdcProbeSlotLost},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cdcProbeOutcome(&tc.res); got != tc.want {
				t.Fatalf("outcome = %q, want %q", got, tc.want)
			}
		})
	}
	if got := cdcProbeOutcome(nil); got != cdcProbeBootstrapping {
		t.Fatalf("nil result outcome = %q, want %q", got, cdcProbeBootstrapping)
	}
}

func TestCDCMetricsRecord(t *testing.T) {
	m, reader := newTestCDCMetrics(t, time.UnixMicro(10_000_000))
	ctx := context.Background()

	m.recordProbe(ctx, &cdcProbeResult{ManifestExists: true, HasC: true, SlotExists: true, SeedComplete: true})
	m.recordProbe(ctx, &cdcProbeResult{ManifestExists: true, HasC: true, SlotExists: true, SeedComplete: true})
	m.recordProbe(ctx, &cdcProbeResult{ManifestExists: true, HasC: true, SeedComplete: true}) // slot gone
	m.recordProbe(ctx, nil)                                                                   // ignored
	m.recordActivityAttempt(ctx, cdcMetricActivityApplier, 1)                                 // the first attempt is no restart
	m.recordActivityAttempt(ctx, cdcMetricActivityApplier, 2)
	m.recordActivityAttempt(ctx, cdcMetricActivityApplier, 7)
	m.recordSlot(ctx, slotObs{exists: true, active: true, walStatus: "reserved", retained: 4096}, 1<<20)
	m.recordApplierLag(ctx, 2_000_000) // committed 8 s before the fixed clock
	m.recordApplierLag(ctx, 0)         // ignored: no commit time

	ms := collectCDCMetrics(t, reader)
	if v, ok := cdcCounterValue(t, ms, MetricCDCProbeTotal, "result", cdcProbeHealthy); !ok || v != 2 {
		t.Fatalf("probe healthy = %d (found %v), want 2", v, ok)
	}
	if v, ok := cdcCounterValue(t, ms, MetricCDCProbeTotal, "result", cdcProbeSlotLost); !ok || v != 1 {
		t.Fatalf("probe slot_lost = %d (found %v), want 1", v, ok)
	}
	if v, ok := cdcCounterValue(t, ms, MetricCDCActivityRestartsTotal, "activity", cdcMetricActivityApplier); !ok || v != 2 {
		t.Fatalf("applier restarts = %d (found %v), want 2", v, ok)
	}
	if _, ok := cdcCounterValue(t, ms, MetricCDCActivityRestartsTotal, "activity", cdcMetricActivityStager); ok {
		t.Fatal("stager restarts recorded although no stager attempt was reported")
	}
	for name, want := range map[string]int64{
		MetricCDCSlotRetainedBytes: 4096,
		MetricCDCSlotBudgetBytes:   1 << 20,
		MetricCDCApplierLagSeconds: 8,
	} {
		if v, ok := cdcGaugeValue(t, ms, name); !ok || v != want {
			t.Fatalf("%s = %d (found %v), want %d", name, v, ok, want)
		}
		if _, ok := ms[telemetry.TimestampMetricName(name)]; !ok {
			t.Fatalf("%s has no timestamp series", name)
		}
	}
}

// The views pass counter separates a pass that built every view from one that
// failed, and ignores a pass that ended with its context.
func TestCDCMetricsViewsPass(t *testing.T) {
	m, reader := newTestCDCMetrics(t, time.Now())
	ctx := context.Background()
	failure := errors.New("ensure view for a table: unresolved column")

	m.recordViewsPass(ctx, nil)
	m.recordViewsPass(ctx, failure)
	m.recordViewsPass(ctx, failure)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	m.recordViewsPass(cancelled, context.Canceled) // not counted: the pass did not finish

	ms := collectCDCMetrics(t, reader)
	if v, ok := cdcCounterValue(t, ms, MetricCDCViewsPassTotal, "result", cdcViewsPassOK); !ok || v != 1 {
		t.Fatalf("views pass ok = %d (found %v), want 1", v, ok)
	}
	if v, ok := cdcCounterValue(t, ms, MetricCDCViewsPassTotal, "result", cdcViewsPassError); !ok || v != 2 {
		t.Fatalf("views pass error = %d (found %v), want 2", v, ok)
	}
}

// A slot that is gone keeps the budget fresh and leaves the retained size
// alone, so its timestamp series shows the value is stale.
func TestCDCMetricsSlotAbsent(t *testing.T) {
	m, reader := newTestCDCMetrics(t, time.Now())
	m.recordSlot(context.Background(), slotObs{}, 512)
	ms := collectCDCMetrics(t, reader)
	if v, ok := cdcGaugeValue(t, ms, MetricCDCSlotBudgetBytes); !ok || v != 512 {
		t.Fatalf("budget = %d (found %v), want 512", v, ok)
	}
	if _, ok := cdcGaugeValue(t, ms, MetricCDCSlotRetainedBytes); ok {
		t.Fatal("retained bytes recorded for a slot that does not exist")
	}
}

// Metrics are optional: every recorder accepts a nil receiver.
func TestCDCMetricsNilSafe(t *testing.T) {
	var m *cdcMetrics
	ctx := context.Background()
	m.recordProbe(ctx, &cdcProbeResult{})
	m.recordActivityAttempt(ctx, cdcMetricActivitySeed, 3)
	m.recordSlot(ctx, slotObs{exists: true}, 1)
	m.recordApplierLag(ctx, 1)
	m.recordViewsPass(ctx, errors.New("views"))
	(&Service{}).recordActivityAttempt(ctx, cdcMetricActivitySeed) // no metrics, no activity context
}

func TestCDCLagSeconds(t *testing.T) {
	now := time.UnixMicro(10_000_000)
	if got := cdcLagSeconds(now, 2_500_000); got != 7 {
		t.Fatalf("lag = %d, want 7 (whole seconds)", got)
	}
	if got := cdcLagSeconds(now, 12_000_000); got != 0 {
		t.Fatalf("lag = %d, want 0 for a commit time ahead of the worker's clock", got)
	}
}

// The decoder carries the source commit time into the transaction, and the
// change-log record stays readable in both directions: a record without the
// field decodes as "no commit time", and a zero commit time is not written.
func TestDecoderCommitCarriesCommitTime(t *testing.T) {
	d := newDecoder()
	d.cur = &decodedTxn{}
	at := time.UnixMicro(1_700_000_000_123_456)
	txn, err := d.commit(&pglogrepl.CommitMessage{CommitLSN: 100, TransactionEndLSN: 110, CommitTime: at})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if txn.CommitTimeUS != at.UnixMicro() {
		t.Fatalf("CommitTimeUS = %d, want %d", txn.CommitTimeUS, at.UnixMicro())
	}
	b, err := json.Marshal(txn)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(b), `"CommitTimeUS":1700000000123456`) {
		t.Fatalf("record lacks the commit time: %s", b)
	}

	d.cur = &decodedTxn{}
	txn, err = d.commit(&pglogrepl.CommitMessage{CommitLSN: 200, TransactionEndLSN: 210})
	if err != nil {
		t.Fatalf("commit without a time: %v", err)
	}
	if b, err = json.Marshal(txn); err != nil || strings.Contains(string(b), "CommitTimeUS") {
		t.Fatalf("a zero commit time must not be written: %s (err %v)", b, err)
	}
	var old decodedTxn
	if err := json.Unmarshal([]byte(`{"CommitLSN":300,"EndLSN":310,"Changes":null}`), &old); err != nil {
		t.Fatalf("record staged before the field existed: %v", err)
	}
	if old.CommitTimeUS != 0 {
		t.Fatalf("CommitTimeUS = %d for a record without the field, want 0", old.CommitTimeUS)
	}
}

// failingStream refuses every record, like an ingest that keeps failing.
type failingStream struct{}

func (failingStream) IngestRecordOffset(interface{}) (int64, error) {
	return 0, errors.New("ingest refused")
}
func (failingStream) Flush() error { return nil }
func (failingStream) Close() error { return nil }

// The applier samples the lag once per segment, from the oldest transaction it
// has to write and before the write, so an applier that fails on a segment
// still reports how old that segment is.
func TestApplySegmentSamplesLag(t *testing.T) {
	now := time.UnixMicro(100_000_000)
	m, reader := newTestCDCMetrics(t, now)
	a, _ := newTestApplier(t, newMemLog())
	a.metrics = m
	a.cFloor = 200 // the first transaction is covered by the seed and is not sampled

	covered, oldest, newest := mkTxn(100, 110, 1), mkTxn(200, 210, 2), mkTxn(300, 310, 3)
	covered.CommitTimeUS = 10_000_000 // 90 s old, never written
	oldest.CommitTimeUS = 40_000_000  // 60 s old
	newest.CommitTimeUS = 95_000_000  // 5 s old
	if n, err := a.applySegment(context.Background(), "k", encodeSegment(t, covered, oldest, newest)); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v, want 2", n, err)
	}
	if v, ok := cdcGaugeValue(t, collectCDCMetrics(t, reader), MetricCDCApplierLagSeconds); !ok || v != 60 {
		t.Fatalf("lag = %d (found %v), want 60: the oldest transaction the segment writes", v, ok)
	}

	// A segment staged before the change-log carried a commit time is applied and not sampled.
	m2, reader2 := newTestCDCMetrics(t, now)
	a.metrics = m2
	if n, err := a.applySegment(context.Background(), "k-old", encodeSegment(t, mkTxn(400, 410, 4))); err != nil || n != 1 {
		t.Fatalf("segment without commit times: n=%d err=%v, want 1", n, err)
	}
	if _, ok := cdcGaugeValue(t, collectCDCMetrics(t, reader2), MetricCDCApplierLagSeconds); ok {
		t.Fatal("lag recorded for a segment without commit times")
	}

	// A write that fails still leaves the sample.
	m3, reader3 := newTestCDCMetrics(t, now)
	a.metrics = m3
	a.streams = map[string]ingestStream{}
	a.openStream = func(string) (ingestStream, error) { return failingStream{}, nil }
	stuck := mkTxn(500, 510, 5)
	stuck.CommitTimeUS = 70_000_000 // 30 s old
	if _, err := a.applySegment(context.Background(), "k-stuck", encodeSegment(t, stuck)); err == nil {
		t.Fatal("the failing stream must fail the segment")
	}
	if v, ok := cdcGaugeValue(t, collectCDCMetrics(t, reader3), MetricCDCApplierLagSeconds); !ok || v != 30 {
		t.Fatalf("lag = %d (found %v), want 30 although the write failed", v, ok)
	}
}
