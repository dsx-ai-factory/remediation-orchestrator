// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/exemplar"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.27.0"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/version"
)

// OTelConfig holds configuration for the OpenTelemetry SDK setup.
type OTelConfig struct {
	MetricsEndpoint string
	TracesEndpoint  string
	EnvironmentID   string
	// ContextAttributes adds attributes from the recording context to synchronous
	// metric measurements and newly started spans.
	ContextAttributes ExtractAttrs
}

// SetupOTelSDK bootstraps the OpenTelemetry pipeline.
// If it does not return an error, make sure to call shutdown for proper cleanup.
func SetupOTelSDK(ctx context.Context, cfg OTelConfig) (shutdown func(context.Context) error, h http.Handler, err error) {
	var shutdownFuncs []func(context.Context) error

	// shutdown calls cleanup functions registered via shutdownFuncs.
	// The errors from the calls are joined.
	// Each registered cleanup will be invoked once.
	shutdown = func(ctx context.Context) error {
		var shutdownErr error
		for _, fn := range shutdownFuncs {
			shutdownErr = errors.Join(shutdownErr, fn(ctx))
		}
		shutdownFuncs = nil
		return shutdownErr
	}

	// handleErr calls shutdown for cleanup and makes sure that all errors are returned.
	handleErr := func(inErr error) {
		err = errors.Join(inErr, shutdown(ctx))
	}

	res := buildResourceAttributes(cfg.EnvironmentID)

	// Set up propagator.
	prop := newPropagator()
	otel.SetTextMapPropagator(prop)

	// Set up trace provider.
	tracerProvider, err := newTraceProvider(ctx, cfg.TracesEndpoint, res, cfg.ContextAttributes)
	if err != nil {
		handleErr(err)
		return shutdown, h, err
	}
	shutdownFuncs = append(shutdownFuncs, tracerProvider.Shutdown)
	otel.SetTracerProvider(tracerProvider)

	// Set up meter provider.
	meterProvider, err := newMeterProvider(ctx, cfg.MetricsEndpoint, res)
	if err != nil {
		handleErr(err)
		return shutdown, h, err
	}
	shutdownFuncs = append(shutdownFuncs, meterProvider.Shutdown)
	if cfg.ContextAttributes != nil {
		otel.SetMeterProvider(WithContextAttributes(meterProvider, cfg.ContextAttributes))
	} else {
		otel.SetMeterProvider(meterProvider)
	}

	// Start runtime metrics collection
	err = runtime.Start(runtime.WithMeterProvider(meterProvider))
	if err != nil {
		handleErr(err)
		return shutdown, h, err
	}

	h = otelhttp.NewHandler(nil, "metrics")
	// not doing logging here for now, as of October 2024, logging in otel seems a bit too cutting edge

	return shutdown, h, err
}

func newPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

func newTraceProvider(ctx context.Context, endpoint string, res *resource.Resource, attrs ExtractAttrs) (*trace.TracerProvider, error) {
	traceExporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpoint(endpoint), otlptracehttp.WithInsecure())
	if err != nil {
		return nil, err
	}

	opts := []trace.TracerProviderOption{
		trace.WithBatcher(traceExporter, trace.WithBatchTimeout(time.Second)),
		trace.WithResource(res),
		trace.WithIDGenerator(workflowIDGenerator{}),
	}
	if attrs != nil {
		opts = append(opts, trace.WithSpanProcessor(contextAttributesSpanProcessor{attrs: attrs}))
	}
	traceProvider := trace.NewTracerProvider(opts...)
	return traceProvider, nil
}

func newMeterProvider(ctx context.Context, endpoint string, res *resource.Resource) (*metric.MeterProvider, error) {
	metricExporter, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpoint(endpoint), otlpmetrichttp.WithInsecure())
	if err != nil {
		return nil, err
	}

	prometheusExporter, err := prometheus.New()
	if err != nil {
		return nil, fmt.Errorf("creating prometheus exporter: %w", err)
	}

	// Disable metric exemplars: OTel's default TraceBasedFilter allocates a
	// per-series reservoir sized to GOMAXPROCS and allocates full-capacity
	// exemplar slices on every collect cycle even when no exemplars are recorded.
	meterProvider := metric.NewMeterProvider(
		metric.WithReader(metric.NewPeriodicReader(metricExporter, metric.WithInterval(10*time.Second))),
		metric.WithReader(prometheusExporter),
		metric.WithResource(res),
		metric.WithExemplarFilter(exemplar.AlwaysOffFilter),
	)

	return meterProvider, nil
}

// buildResourceAttributes creates OpenTelemetry resource attributes with basic
// service info that doesn't change during the process lifetime.
func buildResourceAttributes(environmentID string) *resource.Resource {
	attrs := []attribute.KeyValue{
		semconv.ServiceName("maestro"),
		semconv.ServiceVersion(version.Version),
	}

	if environmentID != "" {
		attrs = append(
			attrs,
			semconv.DeploymentName(environmentID),
		)
	}

	// Add pod name so k8sattributes processor can match to pod and add metadata
	if hostname := os.Getenv("HOSTNAME"); hostname != "" {
		attrs = append(attrs, semconv.K8SPodName(hostname))
	}

	return resource.NewWithAttributes(semconv.SchemaURL, attrs...)
}
