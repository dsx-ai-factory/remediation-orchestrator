// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package llmclient

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	metricLLMInputTokens    = "maestro_llm_input_tokens_total"
	metricLLMOutputTokens   = "maestro_llm_output_tokens_total"
	metricLLMRequestsTotal  = "maestro_llm_requests_total"
	metricLLMFailuresTotal  = "maestro_llm_failures_total"
	metricLLMRetriesTotal   = "maestro_llm_retries_total"
	metricLLMFallbacksTotal = "maestro_llm_fallbacks_total"
	metricLLMLatencySeconds = "maestro_llm_latency_seconds"
)

type llmMetrics struct {
	requestsCounter  metric.Int64Counter
	failuresCounter  metric.Int64Counter
	retriesCounter   metric.Int64Counter
	fallbacksCounter metric.Int64Counter
	inputTokens      metric.Int64Counter
	outputTokens     metric.Int64Counter
	latencyHist      metric.Float64Histogram
}

func newLLMMetrics() (*llmMetrics, error) {
	meter := otel.GetMeterProvider().Meter(
		"maestro-llm-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	requestsCounter, err := meter.Int64Counter(metricLLMRequestsTotal,
		metric.WithDescription("Total number of LLM requests"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create requests counter: %w", err)
	}

	failuresCounter, err := meter.Int64Counter(metricLLMFailuresTotal,
		metric.WithDescription("Total number of failed LLM requests"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create failures counter: %w", err)
	}

	retriesCounter, err := meter.Int64Counter(metricLLMRetriesTotal,
		metric.WithDescription("Total number of LLM retries"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create retries counter: %w", err)
	}

	fallbacksCounter, err := meter.Int64Counter(metricLLMFallbacksTotal,
		metric.WithDescription("Total number of LLM fallbacks"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create fallbacks counter: %w", err)
	}

	inputTokens, err := meter.Int64Counter(metricLLMInputTokens,
		metric.WithDescription("Total number of input tokens sent to LLM"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create input tokens counter: %w", err)
	}

	outputTokens, err := meter.Int64Counter(metricLLMOutputTokens,
		metric.WithDescription("Total number of output tokens received from LLM"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create output tokens counter: %w", err)
	}

	latencyHist, err := meter.Float64Histogram(metricLLMLatencySeconds,
		metric.WithDescription("LLM request latency in seconds"),
		metric.WithExplicitBucketBoundaries(0.25, 0.5, 1, 2, 5, 10, 30, 60, 120),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create latency histogram: %w", err)
	}

	return &llmMetrics{
		requestsCounter:  requestsCounter,
		failuresCounter:  failuresCounter,
		retriesCounter:   retriesCounter,
		fallbacksCounter: fallbacksCounter,
		inputTokens:      inputTokens,
		outputTokens:     outputTokens,
		latencyHist:      latencyHist,
	}, nil
}

func (m *llmMetrics) recordSuccess(ctx context.Context, result *ChatResult) {
	if result == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("caller", result.CallerName),
		attribute.String("capability", result.Capability),
		attribute.String("model", result.Model),
		attribute.String("provider", "configured_endpoint"),
		attribute.String("result", "success"),
	)
	m.requestsCounter.Add(ctx, 1, attrs)
	if result.Retries > 0 {
		m.retriesCounter.Add(ctx, int64(result.Retries), attrs)
	}
	if result.Fallbacks > 0 {
		m.fallbacksCounter.Add(ctx, int64(result.Fallbacks), attrs)
	}
	m.latencyHist.Record(ctx, result.ElapsedSeconds, attrs)
	m.inputTokens.Add(ctx, int64(result.InputTokens), attrs)
	m.outputTokens.Add(ctx, int64(result.OutputTokens), attrs)
}

func (m *llmMetrics) recordFailure(ctx context.Context, caller, capability, model string, retries, fallbacks int, elapsed float64) {
	attrs := metric.WithAttributes(
		attribute.String("caller", caller),
		attribute.String("capability", capability),
		attribute.String("model", model),
		attribute.String("provider", "configured_endpoint"),
		attribute.String("result", "failure"),
	)
	m.requestsCounter.Add(ctx, 1, attrs)
	m.failuresCounter.Add(ctx, 1, attrs)
	if retries > 0 {
		m.retriesCounter.Add(ctx, int64(retries), attrs)
	}
	if fallbacks > 0 {
		m.fallbacksCounter.Add(ctx, int64(fallbacks), attrs)
	}
	m.latencyHist.Record(ctx, elapsed, attrs)
}
