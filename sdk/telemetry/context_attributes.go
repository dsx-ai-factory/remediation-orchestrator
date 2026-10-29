// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// ExtractAttrs extracts attributes, such as tenant, from a context.
type ExtractAttrs func(context.Context) []attribute.KeyValue

// WithContextAttributes adds attributes from the recording context to synchronous
// metric measurements. Attributes supplied by the caller take precedence when
// keys overlap.
func WithContextAttributes(mp metric.MeterProvider, attrs ExtractAttrs) metric.MeterProvider {
	return contextAttributesMeterProvider{MeterProvider: mp, attrs: attrs}
}

// contextAttributesMeterProvider wraps the standard OTEL MeterProvider so that
// we can extract attributes (like `tenant`) from the current context.
//
// There isn't a native hook that allows this. We can't set fixed attributes on
// the meter because meters are reused across tenants. Explicitly extracting the
// attributes from context at every Add and Record call site is tedious and has let
// values slip through the cracks.
type contextAttributesMeterProvider struct {
	metric.MeterProvider
	attrs ExtractAttrs
}

func (p contextAttributesMeterProvider) Meter(name string, opts ...metric.MeterOption) metric.Meter {
	return contextAttributesMeter{Meter: p.MeterProvider.Meter(name, opts...), attrs: p.attrs}
}

type contextAttributesMeter struct {
	metric.Meter
	attrs ExtractAttrs
}

func (m contextAttributesMeter) Int64Counter(name string, opts ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	inst, err := m.Meter.Int64Counter(name, opts...)
	return int64Counter{Int64Counter: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Float64Counter(name string, opts ...metric.Float64CounterOption) (metric.Float64Counter, error) {
	inst, err := m.Meter.Float64Counter(name, opts...)
	return float64Counter{Float64Counter: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Int64UpDownCounter(name string, opts ...metric.Int64UpDownCounterOption) (metric.Int64UpDownCounter, error) {
	inst, err := m.Meter.Int64UpDownCounter(name, opts...)
	return int64UpDownCounter{Int64UpDownCounter: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Float64UpDownCounter(name string, opts ...metric.Float64UpDownCounterOption) (metric.Float64UpDownCounter, error) {
	inst, err := m.Meter.Float64UpDownCounter(name, opts...)
	return float64UpDownCounter{Float64UpDownCounter: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Int64Histogram(name string, opts ...metric.Int64HistogramOption) (metric.Int64Histogram, error) {
	inst, err := m.Meter.Int64Histogram(name, opts...)
	return int64Histogram{Int64Histogram: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Float64Histogram(name string, opts ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	inst, err := m.Meter.Float64Histogram(name, opts...)
	return float64Histogram{Float64Histogram: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Int64Gauge(name string, opts ...metric.Int64GaugeOption) (metric.Int64Gauge, error) {
	inst, err := m.Meter.Int64Gauge(name, opts...)
	return int64Gauge{Int64Gauge: inst, attrs: m.attrs}, err
}

func (m contextAttributesMeter) Float64Gauge(name string, opts ...metric.Float64GaugeOption) (metric.Float64Gauge, error) {
	inst, err := m.Meter.Float64Gauge(name, opts...)
	return float64Gauge{Float64Gauge: inst, attrs: m.attrs}, err
}

type int64Counter struct {
	metric.Int64Counter
	attrs ExtractAttrs
}

func (c int64Counter) Add(ctx context.Context, incr int64, opts ...metric.AddOption) {
	c.Int64Counter.Add(ctx, incr, addOptions(ctx, c.attrs, opts)...)
}

type float64Counter struct {
	metric.Float64Counter
	attrs ExtractAttrs
}

func (c float64Counter) Add(ctx context.Context, incr float64, opts ...metric.AddOption) {
	c.Float64Counter.Add(ctx, incr, addOptions(ctx, c.attrs, opts)...)
}

type int64UpDownCounter struct {
	metric.Int64UpDownCounter
	attrs ExtractAttrs
}

func (c int64UpDownCounter) Add(ctx context.Context, incr int64, opts ...metric.AddOption) {
	c.Int64UpDownCounter.Add(ctx, incr, addOptions(ctx, c.attrs, opts)...)
}

type float64UpDownCounter struct {
	metric.Float64UpDownCounter
	attrs ExtractAttrs
}

func (c float64UpDownCounter) Add(ctx context.Context, incr float64, opts ...metric.AddOption) {
	c.Float64UpDownCounter.Add(ctx, incr, addOptions(ctx, c.attrs, opts)...)
}

type int64Histogram struct {
	metric.Int64Histogram
	attrs ExtractAttrs
}

func (h int64Histogram) Record(ctx context.Context, value int64, opts ...metric.RecordOption) {
	h.Int64Histogram.Record(ctx, value, recordOptions(ctx, h.attrs, opts)...)
}

type float64Histogram struct {
	metric.Float64Histogram
	attrs ExtractAttrs
}

func (h float64Histogram) Record(ctx context.Context, value float64, opts ...metric.RecordOption) {
	h.Float64Histogram.Record(ctx, value, recordOptions(ctx, h.attrs, opts)...)
}

type int64Gauge struct {
	metric.Int64Gauge
	attrs ExtractAttrs
}

func (g int64Gauge) Record(ctx context.Context, value int64, opts ...metric.RecordOption) {
	g.Int64Gauge.Record(ctx, value, recordOptions(ctx, g.attrs, opts)...)
}

type float64Gauge struct {
	metric.Float64Gauge
	attrs ExtractAttrs
}

func (g float64Gauge) Record(ctx context.Context, value float64, opts ...metric.RecordOption) {
	g.Float64Gauge.Record(ctx, value, recordOptions(ctx, g.attrs, opts)...)
}

func addOptions(ctx context.Context, attrs ExtractAttrs, opts []metric.AddOption) []metric.AddOption {
	kvs := attrs(ctx)
	if len(kvs) == 0 {
		return opts
	}
	// Caller options come last so their attributes override context-derived attributes.
	return append([]metric.AddOption{metric.WithAttributes(kvs...)}, opts...)
}

func recordOptions(ctx context.Context, attrs ExtractAttrs, opts []metric.RecordOption) []metric.RecordOption {
	kvs := attrs(ctx)
	if len(kvs) == 0 {
		return opts
	}
	return append([]metric.RecordOption{metric.WithAttributes(kvs...)}, opts...)
}
