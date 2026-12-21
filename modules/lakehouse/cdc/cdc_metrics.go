// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_metrics.go — health metrics of the CDC pipeline, exported through the
// process meter provider like the other modules' metrics, so the same
// dashboards and alert rules can watch this pipeline. Counters answer "is it
// still happening": a stopped worker cannot keep incrementing them. Values
// at a point in time use timestamped gauges, so a stale value can be told
// from a fresh one. Every recorder is nil-safe: metrics are optional, and a
// failed registration never affects the pipeline. Nothing here is recorded
// from workflow code.

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/activity"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const cdcMeterName = "maestro-lakehouse-cdc-metrics"

// Metric names. The counters end in _total. Each gauge has a companion
// <name>_last_updated_timestamp series (telemetry.TimestampedIntGauge).
const (
	// MetricCDCProbeTotal counts the manager's probe ticks by outcome (label
	// "result"). A healthy pipeline increments result="healthy" on every
	// tick, so a stopped or stuck manager shows as a counter that no longer
	// increases, and a lost slot as result="slot_lost".
	MetricCDCProbeTotal = "maestro_lakehouse_cdc_probe_total"
	// MetricCDCActivityRestartsTotal counts retries of the long-running
	// activities (label "activity" = seed | stager | applier): each attempt
	// after the first is one restart. A climbing rate means the activity
	// keeps failing.
	MetricCDCActivityRestartsTotal = "maestro_lakehouse_cdc_activity_restarts_total"
	// MetricCDCSlotRetainedBytes is the WAL the replication slot holds on the
	// source. MetricCDCSlotBudgetBytes is the configured size at which the
	// watchdog drops the slot (0 = no budget), exported so a rule can use the
	// ratio without knowing the configuration.
	MetricCDCSlotRetainedBytes = "maestro_lakehouse_cdc_slot_retained_bytes"
	MetricCDCSlotBudgetBytes   = "maestro_lakehouse_cdc_slot_budget_bytes"
	// MetricCDCApplierLagSeconds is the age of the source commit of the
	// oldest transaction in the change-log segment the applier is working on,
	// sampled when it starts on the segment. It is seconds on a pipeline that
	// keeps up, and it grows while the applier retries the same segment.
	MetricCDCApplierLagSeconds = "maestro_lakehouse_cdc_applier_lag_seconds"
	// MetricCDCViewsPassTotal counts runs of the views pass by outcome (label
	// "result" = ok | error). The manager repeats a failed pass until it
	// succeeds, so result="error" keeps increasing while a view cannot be
	// built, for example while a raw table lacks a column the source has.
	MetricCDCViewsPassTotal = "maestro_lakehouse_cdc_views_pass_total"
)

// Probe outcomes (label "result" of MetricCDCProbeTotal).
const (
	cdcProbeHealthy       = "healthy"
	cdcProbeBootstrapping = "bootstrapping"
	cdcProbeSeeding       = "seeding"
	cdcProbeSlotLost      = "slot_lost"
)

// Views pass outcomes (label "result" of MetricCDCViewsPassTotal).
const (
	cdcViewsPassOK    = "ok"
	cdcViewsPassError = "error"
)

// Activity names (label "activity" of MetricCDCActivityRestartsTotal).
const (
	cdcMetricActivitySeed    = "seed"
	cdcMetricActivityStager  = "stager"
	cdcMetricActivityApplier = "applier"
)

type cdcMetrics struct {
	probe     metric.Int64Counter
	restarts  metric.Int64Counter
	viewsPass metric.Int64Counter

	slotRetained *telemetry.TimestampedIntGauge
	slotBudget   *telemetry.TimestampedIntGauge
	applierLag   *telemetry.TimestampedIntGauge

	now func() time.Time
}

// newCDCMetrics registers the CDC instruments on meter.
func newCDCMetrics(meter metric.Meter) (*cdcMetrics, error) {
	m := &cdcMetrics{now: time.Now}
	var err error
	if m.probe, err = meter.Int64Counter(MetricCDCProbeTotal,
		metric.WithDescription("CDC manager probe ticks by outcome (result label).")); err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricCDCProbeTotal, err)
	}
	if m.restarts, err = meter.Int64Counter(MetricCDCActivityRestartsTotal,
		metric.WithDescription("Retries of the long-running CDC activities (activity label).")); err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricCDCActivityRestartsTotal, err)
	}
	if m.viewsPass, err = meter.Int64Counter(MetricCDCViewsPassTotal,
		metric.WithDescription("Runs of the CDC views pass by outcome (result label).")); err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricCDCViewsPassTotal, err)
	}
	gauges := []struct {
		dst        **telemetry.TimestampedIntGauge
		name, desc string
	}{
		{&m.slotRetained, MetricCDCSlotRetainedBytes, "WAL bytes retained by the CDC replication slot."},
		{&m.slotBudget, MetricCDCSlotBudgetBytes, "Configured retained-WAL size at which the watchdog drops the slot (0 = none)."},
		{&m.applierLag, MetricCDCApplierLagSeconds, "Age of the source commit of the oldest transaction in the segment the applier is working on."},
	}
	for _, g := range gauges {
		if *g.dst, err = telemetry.NewTimestampedIntGauge(meter, telemetry.TimestampedIntGaugeConfig{
			GaugeName: g.name, GaugeDescription: g.desc,
		}); err != nil {
			return nil, fmt.Errorf("create %s: %w", g.name, err)
		}
	}
	return m, nil
}

// cdcMetricAttrs attributes a measurement to its tenant the way the other
// modules' metrics do: datacenter_name is the operational tenant ID, and
// tenant may carry the process-wide override for the default tenant.
func cdcMetricAttrs(ctx context.Context, extra ...attribute.KeyValue) metric.MeasurementOption {
	id := tenantcontext.ExecutionTenantIdentityFromContext(ctx)
	attrs := append([]attribute.KeyValue{
		attribute.String("datacenter_name", id.TenantID),
		attribute.String("tenant", tenantcontext.ResolveMetricTenant(id)),
	}, extra...)
	return metric.WithAttributes(attrs...)
}

// cdcProbeOutcome classifies a probe result for MetricCDCProbeTotal.
func cdcProbeOutcome(res *cdcProbeResult) string {
	switch {
	case res == nil || !res.ManifestExists:
		return cdcProbeBootstrapping
	case res.SlotLost, !res.SlotExists && res.SeedComplete:
		return cdcProbeSlotLost
	case !res.SlotExists:
		return cdcProbeBootstrapping
	case !res.SeedComplete:
		return cdcProbeSeeding
	default:
		return cdcProbeHealthy
	}
}

// recordProbe counts one manager probe tick by its outcome.
func (m *cdcMetrics) recordProbe(ctx context.Context, res *cdcProbeResult) {
	if m == nil || res == nil {
		return
	}
	m.probe.Add(ctx, 1, cdcMetricAttrs(ctx, attribute.String("result", cdcProbeOutcome(res))))
}

// recordActivityAttempt counts every attempt after the first as a restart.
func (m *cdcMetrics) recordActivityAttempt(ctx context.Context, activityName string, attempt int32) {
	if m == nil || attempt <= 1 {
		return
	}
	m.restarts.Add(ctx, 1, cdcMetricAttrs(ctx, attribute.String("activity", activityName)))
}

// recordViewsPass counts one run of the views pass by its outcome. A run that
// ended because its context ended (a worker shutting down, a cancelled
// manager) says nothing about the views and is not counted.
func (m *cdcMetrics) recordViewsPass(ctx context.Context, err error) {
	if m == nil {
		return
	}
	result := cdcViewsPassOK
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		result = cdcViewsPassError
	}
	m.viewsPass.Add(ctx, 1, cdcMetricAttrs(ctx, attribute.String("result", result)))
}

// recordSlot records one watchdog observation of the replication slot. The
// budget is recorded on every tick. The retained size is recorded only while
// the slot exists, so its timestamp series goes stale when the slot is gone.
func (m *cdcMetrics) recordSlot(ctx context.Context, obs slotObs, budget int64) {
	if m == nil {
		return
	}
	attrs := cdcMetricAttrs(ctx)
	m.slotBudget.Record(ctx, budget, attrs)
	if obs.exists {
		m.slotRetained.Record(ctx, obs.retained, attrs)
	}
}

// recordApplierLag records the age of a transaction's source commit. A
// transaction without a commit time (staged before the change-log carried
// one) is not sampled.
func (m *cdcMetrics) recordApplierLag(ctx context.Context, commitTimeUS int64) {
	if m == nil || commitTimeUS <= 0 {
		return
	}
	m.applierLag.Record(ctx, cdcLagSeconds(m.now(), commitTimeUS), cdcMetricAttrs(ctx))
}

// cdcLagSeconds is now minus a commit time in Unix microseconds, in whole
// seconds, and never negative (clocks of the source and the worker differ).
func cdcLagSeconds(now time.Time, commitTimeUS int64) int64 {
	lag := now.Sub(time.UnixMicro(commitTimeUS)) / time.Second
	if lag < 0 {
		return 0
	}
	return int64(lag)
}

// recordActivityAttempt counts a retry of one of the long-running activities.
// It does nothing outside an activity context.
func (mod *Service) recordActivityAttempt(ctx context.Context, activityName string) {
	if mod.metrics == nil || !activity.IsActivity(ctx) {
		return
	}
	mod.metrics.recordActivityAttempt(ctx, activityName, activity.GetInfo(ctx).Attempt)
}
